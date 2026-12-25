package log

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"oneclickvirt/service/storage"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"oneclickvirt/global"
	"oneclickvirt/model/config"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// CleanupCoordinator 全局清理协调器，防止并发清理冲突
type CleanupCoordinator struct {
	mu             sync.Mutex
	lastCleanupDay string     // 最后清理的日期
	cleanupOnce    *sync.Once // 每天的清理只执行一次
	ctx            context.Context
}

var (
	globalCleanupCoordinator *CleanupCoordinator
	cleanupCoordinatorOnce   sync.Once
	dailyLogDirectoryPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

// GetCleanupCoordinator 获取全局清理协调器
func GetCleanupCoordinator() *CleanupCoordinator {
	cleanupCoordinatorOnce.Do(func() {
		globalCleanupCoordinator = &CleanupCoordinator{
			cleanupOnce: &sync.Once{},
			ctx:         context.Background(),
		}
	})
	return globalCleanupCoordinator
}

// SetContext 设置上下文（用于优雅关闭）
func (c *CleanupCoordinator) SetContext(ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ctx = ctx
}

// ShouldCleanup 检查是否应该执行清理（每天只允许一次）
func (c *CleanupCoordinator) ShouldCleanup() bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	// 检查上下文是否已取消
	select {
	case <-c.ctx.Done():
		return false
	default:
	}

	todayStr := time.Now().Format("2006-01-02")
	if c.lastCleanupDay != todayStr {
		// 新的一天，重置sync.Once
		c.lastCleanupDay = todayStr
		c.cleanupOnce = &sync.Once{}
		return true
	}
	return false
}

// ExecuteCleanup 执行清理（通过sync.Once保证只执行一次）
func (c *CleanupCoordinator) ExecuteCleanup(cleanupFunc func() error) error {
	var err error
	c.cleanupOnce.Do(func() {
		err = cleanupFunc()
	})
	return err
}

// LogRotationService 日志轮转服务
type LogRotationService struct {
	mu      sync.RWMutex
	writers map[string]*RotatingFileWriter // 跟踪所有创建的writer
}

var (
	logRotationService     *LogRotationService
	logRotationServiceOnce sync.Once
)

// GetLogRotationService 获取日志轮转服务单例
func GetLogRotationService() *LogRotationService {
	logRotationServiceOnce.Do(func() {
		logRotationService = &LogRotationService{
			writers: make(map[string]*RotatingFileWriter),
		}
		// 初始化cleanup coordinator的上下文
		if global.APP_SHUTDOWN_CONTEXT != nil {
			GetCleanupCoordinator().SetContext(global.APP_SHUTDOWN_CONTEXT)
		}
	})
	return logRotationService
}

// Stop 关闭所有日志文件
func (s *LogRotationService) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()

	for level, writer := range s.writers {
		// 先同步数据到磁盘
		if err := writer.Sync(); err != nil {
			// 只记录到stderr，避免递归日志调用
			fmt.Fprintf(os.Stderr, "[WARN] 同步日志文件失败 [%s]: %v\n", level, err)
		}
		// 关闭文件
		if err := writer.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "[WARN] 关闭日志文件失败 [%s]: %v\n", level, err)
		}
	}
	s.writers = make(map[string]*RotatingFileWriter)
}

// GetDefaultDailyLogConfig 获取默认日志分日期配置
func GetDefaultDailyLogConfig() *config.DailyLogConfig {
	storageService := storage.GetStorageService()

	// 从配置文件读取日志保留天数，如果配置为0或负数，则使用默认值7天
	retentionDays := global.GetAppConfig().Zap.RetentionDay
	if retentionDays <= 0 {
		retentionDays = 7
	}

	// 从配置文件读取日志文件大小，如果配置为0或负数，则使用默认值10MB
	maxFileSize := global.GetAppConfig().Zap.MaxFileSize
	if maxFileSize <= 0 {
		maxFileSize = 10
	}

	// 从配置文件读取最大备份数量，如果配置为0或负数，则使用默认值30
	maxBackups := global.GetAppConfig().Zap.MaxBackups
	if maxBackups <= 0 {
		maxBackups = 30
	}

	return &config.DailyLogConfig{
		BaseDir:    storageService.GetLogsPath(),
		MaxSize:    int64(maxFileSize) * 1024 * 1024, // 转换为字节
		MaxBackups: maxBackups,                       // 从配置文件读取备份数量
		MaxAge:     retentionDays,                    // 从配置文件读取保留天数
		LocalTime:  true,                             // 使用本地时间
	}
}

// RotatingFileWriter 可轮转的文件写入器
type RotatingFileWriter struct {
	config       *config.DailyLogConfig
	level        string
	file         *os.File
	size         int64
	mu           sync.Mutex
	currentDate  string // 当前文件所属的日期
	currentFile  string // 当前日期下正在写入的文件
	failCount    int    // 连续失败计数
	lastFailTime time.Time
}

// NewRotatingFileWriter 创建新的可轮转文件写入器
func NewRotatingFileWriter(level string, config *config.DailyLogConfig) *RotatingFileWriter {
	return &RotatingFileWriter{
		config: config,
		level:  level,
	}
}

// Write 实现 io.Writer 接口
func (w *RotatingFileWriter) Write(p []byte) (n int, err error) {
	w.mu.Lock()
	defer func() {
		// 每次写入后都关闭文件，避免文件句柄一直持有
		if w.file != nil {
			_ = w.file.Close()
			w.file = nil
		}
		w.mu.Unlock()
	}()

	// 降级模式：如果连续失败太多次，直接丢弃日志
	if w.failCount > 5 && time.Since(w.lastFailTime) < 10*time.Second {
		return len(p), nil
	}

	now := time.Now()
	if !w.config.LocalTime {
		now = now.UTC()
	}
	todayStr := now.Format("2006-01-02")

	// 检查日期是否变化（轮转触发）
	if w.currentDate != "" && w.currentDate != todayStr {
		// 日期变化，触发清理（异步）
		coordinator := GetCleanupCoordinator()
		if coordinator.ShouldCleanup() {
			go func() {
				_ = coordinator.ExecuteCleanup(func() error {
					return w.cleanup()
				})
			}()
		}
		// 重置大小计数
		w.size = 0
		w.currentFile = ""
	}

	// 构建文件路径
	filename := w.getCurrentLogFilename()
	director := filepath.Dir(filename)

	// 创建目录
	err = os.MkdirAll(director, os.ModePerm)
	if err != nil {
		w.failCount++
		w.lastFailTime = now
		fmt.Fprintf(os.Stderr, "[ERROR] 创建日志目录失败 [%s] %s: %v\n", w.level, director, err)
		return len(p), nil
	}

	// 打开文件（追加模式）
	w.file, err = os.OpenFile(filename, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		w.failCount++
		w.lastFailTime = now
		fmt.Fprintf(os.Stderr, "[ERROR] 打开日志文件失败 [%s] %s: %v\n", w.level, filename, err)
		return len(p), nil
	}
	// Reload the size because writers are intentionally closed after every
	// write and a process restart starts with no in-memory size counter.
	if info, statErr := w.file.Stat(); statErr == nil {
		w.size = info.Size()
	}
	// Rotate before appending when the configured maximum would be exceeded.
	// A single record larger than MaxSize is still written as one record.
	if w.config.MaxSize > 0 && w.size > 0 && w.size+int64(len(p)) > w.config.MaxSize {
		_ = w.file.Close()
		w.file = nil
		filename = w.newRotatedFilename(filepath.Dir(filename), now)
		w.file, err = os.OpenFile(filename, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
		if err != nil {
			w.failCount++
			w.lastFailTime = now
			fmt.Fprintf(os.Stderr, "[ERROR] 打开轮转日志文件失败 [%s] %s: %v\n", w.level, filename, err)
			return len(p), nil
		}
		w.size = 0
	}
	w.currentFile = filename

	// 写入数据
	n, err = w.file.Write(p)
	if err != nil {
		w.failCount++
		w.lastFailTime = now
		fmt.Fprintf(os.Stderr, "[ERROR] 写入日志失败 [%s]: %v\n", w.level, err)
		return len(p), nil
	}

	// 更新状态
	w.failCount = 0
	w.currentDate = todayStr
	w.size += int64(n)

	return n, nil
}

// getCurrentLogFilename 获取当前日志文件名（简化版本）
func (w *RotatingFileWriter) getCurrentLogFilename() string {
	now := time.Now()
	if !w.config.LocalTime {
		now = now.UTC()
	}

	// 创建按日期分组的目录结构：storage/logs/2006-01-02/level.log
	dateStr := now.Format("2006-01-02")
	dateDir := filepath.Join(w.config.BaseDir, dateStr)
	if w.currentFile != "" && filepath.Dir(w.currentFile) == dateDir {
		return w.currentFile
	}

	baseLogFile := filepath.Join(dateDir, fmt.Sprintf("%s.log", w.level))
	if w.config.MaxSize <= 0 {
		return baseLogFile
	}
	if info, err := os.Stat(baseLogFile); err != nil || info.Size() < w.config.MaxSize {
		return baseLogFile
	}
	return w.newRotatedFilename(dateDir, now)
}

func (w *RotatingFileWriter) newRotatedFilename(dateDir string, now time.Time) string {
	timestamp := now.Format("20060102-150405.000000000")
	for index := 0; index < 1000; index++ {
		suffix := ""
		if index > 0 {
			suffix = fmt.Sprintf("-%d", index)
		}
		candidate := filepath.Join(dateDir, fmt.Sprintf("%s-%s%s.log", w.level, timestamp, suffix))
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
	// Keep a deterministic fallback; the subsequent OpenFile error is handled
	// by Write without blocking the application logger.
	return filepath.Join(dateDir, fmt.Sprintf("%s-%s-999.log", w.level, timestamp))
}

// removeOldLogs 清理旧日志
func (w *RotatingFileWriter) removeOldLogs(dir string, days int) error {
	if days <= 0 {
		return nil
	}
	cutoff := time.Now().AddDate(0, 0, -days)
	return filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() && info.ModTime().Before(cutoff) && path != dir {
			err = os.RemoveAll(path)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// cleanup 清理旧的日志文件
func (w *RotatingFileWriter) cleanup() error {
	// 获取所有日期目录
	entries, err := os.ReadDir(w.config.BaseDir)
	if err != nil {
		return err
	}

	var dateDirs []string
	for _, entry := range entries {
		if entry.IsDir() {
			// 检查是否是日期格式的目录名
			if matched, _ := filepath.Match("????-??-??", entry.Name()); matched {
				dateDirs = append(dateDirs, entry.Name())
			}
		}
	}

	// 按日期排序（最新的在前）
	sort.Slice(dateDirs, func(i, j int) bool {
		return dateDirs[i] > dateDirs[j]
	})

	// 计算需要删除的目录（避免重复删除）
	toDelete := make(map[string]bool)

	// 标记超过保留数量的目录
	if len(dateDirs) > w.config.MaxBackups {
		for _, dateDir := range dateDirs[w.config.MaxBackups:] {
			toDelete[dateDir] = true
		}
	}

	// 标记超过保留时间的目录
	cutoff := time.Now().AddDate(0, 0, -w.config.MaxAge)
	cutoffDateStr := cutoff.Format("2006-01-02")
	for _, dateDir := range dateDirs {
		if dateDir < cutoffDateStr {
			toDelete[dateDir] = true
		}
	}

	// 执行删除
	deletedCount := 0
	for dateDir := range toDelete {
		dirPath := filepath.Join(w.config.BaseDir, dateDir)
		if err := os.RemoveAll(dirPath); err != nil {
			// 只记录到stderr，避免递归日志调用
			fmt.Fprintf(os.Stderr, "[WARN] 删除旧日志目录失败 [%s]: %v\n", dirPath, err)
		} else {
			deletedCount++
		}
	}

	// 输出清理结果到stderr
	if deletedCount > 0 {
		fmt.Fprintf(os.Stderr, "[INFO] 清理了 %d 个旧日志目录\n", deletedCount)
	}

	return nil
} // Sync 同步数据到磁盘
func (w *RotatingFileWriter) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.file != nil {
		return w.file.Sync()
	}
	return nil
}

// Close 关闭文件写入器
func (w *RotatingFileWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.file != nil {
		// 关闭前先同步
		_ = w.file.Sync()
		err := w.file.Close()
		w.file = nil
		w.size = 0
		return err
	}
	return nil
}

// CreateDailyLogWriter 创建按日期分存储的日志写入器
func (s *LogRotationService) CreateDailyLogWriter(level string, config *config.DailyLogConfig) zapcore.WriteSyncer {
	rotatingWriter := NewRotatingFileWriter(level, config)

	// 注册writer到管理器
	s.mu.Lock()
	s.writers[level] = rotatingWriter
	s.mu.Unlock()

	// 如果需要同时输出到控制台
	if global.GetAppConfig().Zap.LogInConsole {
		return zapcore.NewMultiWriteSyncer(
			zapcore.AddSync(os.Stdout),
			zapcore.AddSync(rotatingWriter),
		)
	}

	return zapcore.AddSync(rotatingWriter)
}

// CreateDailyLoggerCore 创建支持日志轮转的logger core
func (s *LogRotationService) CreateDailyLoggerCore(level zapcore.Level, config *config.DailyLogConfig) zapcore.Core {
	writer := s.CreateDailyLogWriter(level.String(), config)
	encoder := s.getEncoder()
	return zapcore.NewCore(encoder, writer, level)
}

// CreateDailyLogger 创建支持按日期分存储的logger
func (s *LogRotationService) CreateDailyLogger() *zap.Logger {
	dailyLogConfig := GetDefaultDailyLogConfig()

	// 创建不同级别的日志核心
	cores := make([]zapcore.Core, 0, 7)
	zapCfg := global.GetAppConfig().Zap
	levels := zapCfg.Levels()

	for _, level := range levels {
		core := s.CreateDailyLoggerCore(level, dailyLogConfig)
		cores = append(cores, core)
	}

	logger := zap.New(zapcore.NewTee(cores...))

	if global.GetAppConfig().Zap.ShowLine {
		logger = logger.WithOptions(zap.AddCaller())
	}

	return logger
}

// getEncoder 获取日志编码器
func (s *LogRotationService) getEncoder() zapcore.Encoder {
	zapCfg := global.GetAppConfig().Zap
	encoderConfig := zapcore.EncoderConfig{
		MessageKey:     "message",
		LevelKey:       "level",
		TimeKey:        "time",
		NameKey:        "logger",
		CallerKey:      "caller",
		StacktraceKey:  zapCfg.StacktraceKey,
		LineEnding:     zapcore.DefaultLineEnding,
		EncodeLevel:    zapCfg.LevelEncoder(),
		EncodeTime:     s.customTimeEncoder,
		EncodeDuration: zapcore.SecondsDurationEncoder,
		EncodeCaller:   zapcore.ShortCallerEncoder,
	}

	if zapCfg.Format == "json" {
		return zapcore.NewJSONEncoder(encoderConfig)
	}
	return zapcore.NewConsoleEncoder(encoderConfig)
}

// customTimeEncoder 自定义时间编码器，包含日期信息
func (s *LogRotationService) customTimeEncoder(t time.Time, enc zapcore.PrimitiveArrayEncoder) {
	enc.AppendString(t.Format(global.GetAppConfig().Zap.Prefix + "2006/01/02 - 15:04:05.000"))
}

// CleanupOldLogs 清理旧日志文件（通过全局协调器执行）
func (s *LogRotationService) CleanupOldLogs() error {
	// 使用全局协调器确保不会与rotate的cleanup并发执行
	coordinator := GetCleanupCoordinator()

	// 检查是否应该清理
	if !coordinator.ShouldCleanup() {
		// 今天已经清理过了，跳过
		return nil
	}

	// 通过协调器执行清理（只执行一次）
	return coordinator.ExecuteCleanup(func() error {
		s.mu.Lock()
		defer s.mu.Unlock()

		logConfig := GetDefaultDailyLogConfig()
		cutoffTime := time.Now().AddDate(0, 0, -logConfig.MaxAge)
		cutoffDateStr := cutoffTime.Format("2006-01-02")

		// 获取所有日期目录
		entries, err := os.ReadDir(logConfig.BaseDir)
		if err != nil {
			global.APP_LOG.Error("读取日志目录失败", zap.Error(err))
			return err
		}

		// 收集所有日期目录
		var dateDirs []string
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}

			// 检查是否是日期格式的目录名
			dirName := entry.Name()
			if matched, _ := filepath.Match("????-??-??", dirName); !matched {
				continue
			}
			dateDirs = append(dateDirs, dirName)
		}

		// 按日期排序
		sort.Slice(dateDirs, func(i, j int) bool {
			return dateDirs[i] > dateDirs[j]
		})

		// 收集需要删除的目录（避免重复删除）
		toDelete := make(map[string]bool)

		// 超过保留数量的目录
		if len(dateDirs) > logConfig.MaxBackups {
			for _, dateDir := range dateDirs[logConfig.MaxBackups:] {
				toDelete[dateDir] = true
			}
		}

		// 超过保留时间的目录
		for _, dateDir := range dateDirs {
			if dateDir < cutoffDateStr {
				toDelete[dateDir] = true
			}
		}

		// 执行删除
		cleanedCount := 0
		errorCount := 0
		for dateDir := range toDelete {
			dirPath := filepath.Join(logConfig.BaseDir, dateDir)
			if err := os.RemoveAll(dirPath); err != nil {
				errorCount++
				if errorCount == 1 {
					global.APP_LOG.Warn("删除过期日志目录失败",
						zap.String("dir", dirPath),
						zap.Error(err))
				}
			} else {
				cleanedCount++
			}
		}

		// 汇总记录清理结果
		if cleanedCount > 0 || errorCount > 0 {
			global.APP_LOG.Info("清理过期日志目录完成",
				zap.Int("cleaned", cleanedCount),
				zap.Int("errors", errorCount),
				zap.String("cutoffDate", cutoffDateStr))
		}

		return nil
	})
} // GetLogFiles 获取日志文件列表（按日期分文件夹结构）
func (s *LogRotationService) GetLogFiles() ([]LogFileInfo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	dailyLogConfig := GetDefaultDailyLogConfig()

	var logFiles []LogFileInfo

	// 遍历日志基础目录下的所有子目录
	baseDirEntries, err := os.ReadDir(dailyLogConfig.BaseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return logFiles, nil // 目录不存在，返回空列表
		}
		return nil, fmt.Errorf("读取日志目录失败: %w", err)
	}

	for _, entry := range baseDirEntries {
		if !entry.IsDir() {
			continue
		}

		// 检查目录名是否为日期格式 (YYYY-MM-DD)
		dirName := entry.Name()
		if !dailyLogDirectoryPattern.MatchString(dirName) {
			continue
		}

		// 遍历日期目录下的所有日志文件
		dateDirPath := filepath.Join(dailyLogConfig.BaseDir, dirName)
		logFileEntries, err := os.ReadDir(dateDirPath)
		if err != nil {
			global.APP_LOG.Warn("读取日期目录失败",
				zap.String("dir", dateDirPath),
				zap.Error(err))
			continue
		}

		for _, logEntry := range logFileEntries {
			if logEntry.IsDir() {
				continue
			}

			// 只处理日志文件
			fileName := logEntry.Name()
			ext := filepath.Ext(fileName)
			if ext != ".log" && ext != ".gz" {
				continue
			}

			// 获取文件详细信息
			fullPath := filepath.Join(dateDirPath, fileName)
			fileInfo, err := os.Stat(fullPath)
			if err != nil {
				global.APP_LOG.Warn("获取日志文件信息失败",
					zap.String("file", fullPath),
					zap.Error(err))
				continue
			}

			// 构建相对路径（包含日期目录）
			relPath := filepath.Join(dirName, fileName)

			logFile := LogFileInfo{
				Name:    fileName,
				Path:    relPath,
				Size:    fileInfo.Size(),
				ModTime: fileInfo.ModTime(),
				Date:    dirName, // 日期信息
			}

			logFiles = append(logFiles, logFile)
		}
	}

	// 按修改时间倒序排列（最新的在前）
	sort.Slice(logFiles, func(i, j int) bool {
		return logFiles[i].ModTime.After(logFiles[j].ModTime)
	})

	return logFiles, nil
}

// LogFileInfo 日志文件信息
type LogFileInfo struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
	Date    string    `json:"date"` // 日期字段，格式为 YYYY-MM-DD
}

// ReadLogFile 读取日志文件内容
func (s *LogRotationService) ReadLogFile(filename string, lines int) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	logConfig := GetDefaultDailyLogConfig()
	filePath := filepath.Join(logConfig.BaseDir, filename)

	// 安全检查：确保文件在日志目录内
	absLogDir, err := filepath.Abs(logConfig.BaseDir)
	if err != nil {
		return nil, fmt.Errorf("获取日志目录绝对路径失败: %w", err)
	}

	absFilePath, err := filepath.Abs(filePath)
	if err != nil {
		return nil, fmt.Errorf("获取文件绝对路径失败: %w", err)
	}

	relPath, err := filepath.Rel(absLogDir, absFilePath)
	if err != nil || strings.Contains(relPath, "..") {
		return nil, fmt.Errorf("无效的文件路径")
	}

	// 检查文件是否存在
	if _, err := os.Stat(absFilePath); os.IsNotExist(err) {
		return nil, fmt.Errorf("日志文件不存在: %s", filename)
	}

	var reader io.Reader
	file, err := os.Open(absFilePath)
	if err != nil {
		return nil, fmt.Errorf("打开日志文件失败: %w", err)
	}
	defer file.Close()

	reader = file

	// 逐行读取文件
	var allLines []string
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		allLines = append(allLines, scanner.Text())
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("读取日志文件失败: %w", err)
	}

	// 返回最后N行
	if lines > 0 && len(allLines) > lines {
		return allLines[len(allLines)-lines:], nil
	}

	return allLines, nil
}
