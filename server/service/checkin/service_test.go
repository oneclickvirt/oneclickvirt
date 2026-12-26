package checkin

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"oneclickvirt/global"
	checkinModel "oneclickvirt/model/checkin"
)

func TestDuplicateCheckinErrorHandling(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "gorm sentinel", err: gorm.ErrDuplicatedKey, want: true},
		{name: "mysql", err: &mysqlDriver.MySQLError{Number: 1062}, want: true},
		{name: "sqlite", err: errors.New("UNIQUE constraint failed: checkin_records.user_id, checkin_records.instance_id, checkin_records.checkin_day_key"), want: true},
		{name: "unrelated database failure", err: errors.New("connection refused")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isDuplicateCheckinError(tc.err); got != tc.want {
				t.Fatalf("isDuplicateCheckinError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestConcurrentDailyCheckin(t *testing.T) {
	for _, connections := range []int{1, 8} {
		t.Run(fmt.Sprintf("connections-%d", connections), func(t *testing.T) {
			// A second connection for streak queries would hang the single-connection case.
			runDailyCheckin(t, sqlite.Open(t.TempDir()+"/checkin.db?_busy_timeout=5000&_txlock=immediate"), connections)
		})
	}
}

func TestLocalMySQLConcurrentDailyCheckin(t *testing.T) {
	addr := os.Getenv("OCV_LOCAL_MYSQL_ADDR")
	if addr == "" {
		t.Skip("requires disposable MySQL or MariaDB fixture")
	}
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatal("expected a local database fixture")
	}
	cfg := mysqlDriver.NewConfig()
	cfg.Net, cfg.Addr, cfg.DBName = "tcp", addr, "ocv_local_checkin"
	cfg.User, cfg.Passwd = "oneclickvirt", os.Getenv("OCV_LOCAL_MYSQL_PASSWORD")
	cfg.ParseTime, cfg.Loc = true, time.Local
	cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = 5*time.Second, 5*time.Second, 5*time.Second
	runDailyCheckin(t, mysql.Open(cfg.FormatDSN()), 8)
}

func runDailyCheckin(t *testing.T, dialector gorm.Dialector, connections int) {
	t.Helper()
	db, err := gorm.Open(dialector, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	pool.SetMaxOpenConns(connections)
	if tables, err := db.Migrator().GetTables(); err != nil || len(tables) != 0 {
		t.Fatalf("check-in fixture requires an empty database: %v", err)
	}
	for _, stmt := range []string{
		"CREATE TABLE providers (id INTEGER PRIMARY KEY, enable_checkin BOOLEAN, is_frozen BOOLEAN, deleted_at DATETIME)",
		"CREATE TABLE instances (id INTEGER PRIMARY KEY, provider_id INTEGER, user_id INTEGER, expires_at DATETIME, status VARCHAR(16), is_manual_expiry BOOLEAN, is_frozen BOOLEAN, frozen_reason VARCHAR(32), expiry_stopped BOOLEAN)",
		"INSERT INTO providers VALUES (1, true, false, NULL)",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.AutoMigrate(&checkinModel.CheckinConfig{}, &checkinModel.CheckinVerification{}, &checkinModel.CheckinRecord{}); err != nil {
		t.Fatal(err)
	}
	if err := checkinModel.EnsureDailyCheckinUniqueness(db); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&checkinModel.CheckinConfig{ProviderID: 1, Enabled: true, RenewalDays: 2, CheckinMethod: "captcha"}).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	expiry := now.Add(24 * time.Hour)
	for id := 1; id <= 2; id++ {
		if err := db.Exec("INSERT INTO instances VALUES (?, 1, 7, ?, 'running', false, false, '', false)", id, expiry).Error; err != nil {
			t.Fatal(err)
		}
		prior := checkinModel.CheckinRecord{CreatedAt: now.AddDate(0, 0, -id), UserID: 7, InstanceID: 1, ProviderID: 1, Method: "captcha", RenewalDays: 2, NewExpireAt: expiry}
		if err := db.Create(&prior).Error; err != nil {
			t.Fatal(err)
		}
	}
	oldDB, oldLog := global.GetDB(), global.APP_LOG
	global.SetDB(db)
	global.APP_LOG = zap.NewNop()
	t.Cleanup(func() { global.SetDB(oldDB); global.APP_LOG = oldLog })

	// Each request must pass its own verification to exercise the transaction,
	// even when all other requests already consumed their codes.
	const requests = 8
	attempts := make([]checkinModel.CheckinVerification, requests+1)
	for i := range attempts {
		attempts[i] = checkinModel.CheckinVerification{UserID: 7, InstanceID: 1, Code: fmt.Sprintf("%06d", i+1), Method: "captcha", ExpiredAt: now.Add(time.Minute)}
	}
	attempts[requests].InstanceID = 2
	if err := db.Create(&attempts).Error; err != nil {
		t.Fatal(err)
	}
	var svc Service
	start := make(chan struct{})
	results := make(chan error, requests)
	for _, attempt := range attempts[:requests] {
		go func() {
			<-start
			results <- svc.DoCheckin(7, 1, &DoCheckinRequest{InstanceID: 1, Code: attempt.Code})
		}()
	}
	close(start)
	succeeded, duplicates := 0, 0
	for range requests {
		switch err := <-results; {
		case err == nil:
			succeeded++
		case err.Error() == "今日已签到":
			duplicates++
		default:
			t.Errorf("unexpected daily check-in result: %v", err)
		}
	}
	if succeeded != 1 || duplicates != requests-1 {
		t.Errorf("check-ins accepted=%d, duplicates=%d", succeeded, duplicates)
	}
	if err := svc.DoCheckin(7, 2, &DoCheckinRequest{InstanceID: 2, Code: attempts[requests].Code}); err != nil {
		t.Fatalf("another instance must still qualify: %v", err)
	}
	for id := 1; id <= 2; id++ {
		var records []checkinModel.CheckinRecord
		if err := db.Where("instance_id = ? AND checkin_date = ?", id, now.Format(time.DateOnly)).Find(&records).Error; err != nil {
			t.Fatal(err)
		}
		var instance struct{ ExpiresAt time.Time }
		if err := db.Table("instances").Where("id = ?", id).Take(&instance).Error; err != nil {
			t.Fatal(err)
		}
		// The third consecutive day earns a one-day bonus on each instance.
		want := expiry.Add(72 * time.Hour)
		if len(records) != 1 || records[0].RenewalDays != 3 || !records[0].NewExpireAt.Equal(want) || !instance.ExpiresAt.Equal(want) {
			t.Errorf("instance %d: expiry=%v, records=%+v, want one renewal until %v", id, instance.ExpiresAt, records, want)
		}
	}
}
