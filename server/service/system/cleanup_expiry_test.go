package system

import (
	"fmt"
	"testing"
	"time"

	"oneclickvirt/global"
	adminModel "oneclickvirt/model/admin"
	providerModel "oneclickvirt/model/provider"

	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestCleanupExpiredInstancesStopPolicyIsIdempotent(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:expiry_cleanup_%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
		IgnoreRelationshipsWhenMigrating:         true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&providerModel.Instance{}, &adminModel.Task{}); err != nil {
		t.Fatal(err)
	}
	oldDB, oldLog, oldScheduler := global.GetDB(), global.APP_LOG, global.APP_SCHEDULER
	global.SetDB(db)
	global.APP_LOG = zap.NewNop()
	global.APP_SCHEDULER = nil
	t.Cleanup(func() {
		global.SetDB(oldDB)
		global.APP_LOG = oldLog
		global.APP_SCHEDULER = oldScheduler
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	expiredAt := time.Now().Add(-time.Hour)
	instance := providerModel.Instance{
		Name:       "expiry-stop-instance",
		Provider:   "expiry-stop-test",
		ProviderID: 9,
		UserID:     42,
		Status:     "running",
		ExpiresAt:  &expiredAt,
	}
	if err := db.Create(&instance).Error; err != nil {
		t.Fatal(err)
	}

	cleanup := GetInstanceCleanupService()
	if err := cleanup.stopExpiredInstance(&instance); err != nil {
		t.Fatal(err)
	}
	if err := cleanup.stopExpiredInstance(&instance); err != nil {
		t.Fatal(err)
	}
	var saved providerModel.Instance
	if err := db.First(&saved, instance.ID).Error; err != nil {
		t.Fatal(err)
	}
	if saved.Status != "stopping" || !saved.IsFrozen || !saved.ExpiryStopped {
		t.Fatalf("expired instance state = status:%q frozen:%t expiryStopped:%t", saved.Status, saved.IsFrozen, saved.ExpiryStopped)
	}
	var activeStops int64
	if err := db.Model(&adminModel.Task{}).
		Where("instance_id = ? AND task_type = ? AND status IN ?", instance.ID, "stop", []string{"pending", "running", "processing", "cancelling"}).
		Count(&activeStops).Error; err != nil {
		t.Fatal(err)
	}
	if activeStops != 1 {
		t.Fatalf("active stop task count = %d, want 1", activeStops)
	}
}

func TestCleanupExpiredInstancesProcessesKeysetBatches(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:expiry_cleanup_batches_%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
		IgnoreRelationshipsWhenMigrating:         true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&providerModel.Provider{}, &providerModel.Instance{}); err != nil {
		t.Fatal(err)
	}
	oldDB, oldLog := global.GetDB(), global.APP_LOG
	global.SetDB(db)
	global.APP_LOG = zap.NewNop()
	t.Cleanup(func() {
		global.SetDB(oldDB)
		global.APP_LOG = oldLog
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	node := providerModel.Provider{Name: "expiry-batch-test", Type: "docker", InstanceExpiryAction: providerModel.InstanceExpiryActionFreeze}
	if err := db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	expiredAt := time.Now().Add(-time.Hour)
	instances := make([]providerModel.Instance, 205)
	for index := range instances {
		instances[index] = providerModel.Instance{
			UUID:       fmt.Sprintf("expiry-batch-%d", index),
			Name:       fmt.Sprintf("expiry-batch-%d", index),
			Provider:   node.Name,
			ProviderID: node.ID,
			Status:     "stopped",
			ExpiresAt:  &expiredAt,
		}
	}
	if err := db.CreateInBatches(&instances, 100).Error; err != nil {
		t.Fatal(err)
	}

	if err := GetInstanceCleanupService().CleanupExpiredInstances(); err != nil {
		t.Fatal(err)
	}
	var frozenCount int64
	if err := db.Model(&providerModel.Instance{}).Where("is_frozen = ? AND frozen_reason = ?", true, "expired").Count(&frozenCount).Error; err != nil {
		t.Fatal(err)
	}
	if frozenCount != int64(len(instances)) {
		t.Fatalf("frozen expired instances = %d, want %d", frozenCount, len(instances))
	}
}
