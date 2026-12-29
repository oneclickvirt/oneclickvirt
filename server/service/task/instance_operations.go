package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"oneclickvirt/global"
	adminModel "oneclickvirt/model/admin"
	providerModel "oneclickvirt/model/provider"
	providerCore "oneclickvirt/provider"
	traffic_monitor "oneclickvirt/service/admin/traffic_monitor"
	agentLifecycle "oneclickvirt/service/agent"
	"oneclickvirt/service/interfaces"
	provider2 "oneclickvirt/service/provider"
	"oneclickvirt/service/resources"
	"oneclickvirt/service/traffic"
	"oneclickvirt/service/trafficfinal"
	"oneclickvirt/utils"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var errLifecycleTaskCancelled = errors.New("任务已取消")

// lockLifecycleTaskAndInstance allows failure recovery only while the task is
// still running. Successful provider results use lockLifecycleResultAndInstance
// because a cancellation request cannot undo an operation already confirmed
// by the provider.
func lockLifecycleTaskAndInstance(tx *gorm.DB, taskID, instanceID uint, expectedStatuses ...string) (providerModel.Instance, error) {
	return lockLifecycleTaskAndInstanceForStatuses(tx, taskID, instanceID, []string{mainTaskStatusRunning}, expectedStatuses...)
}

// A provider operation may finish after its task has entered cancelling. Keep
// the confirmed runtime state in that case; cancellation cleanup only restores
// an instance that is still in this task's transition state.
func lockLifecycleResultAndInstance(tx *gorm.DB, taskID, instanceID uint, expectedStatuses ...string) (providerModel.Instance, error) {
	return lockLifecycleTaskAndInstanceForStatuses(tx, taskID, instanceID, []string{mainTaskStatusRunning, mainTaskStatusCancelling}, expectedStatuses...)
}

func lockLifecycleTaskAndInstanceForStatuses(tx *gorm.DB, taskID, instanceID uint, allowedTaskStatuses []string, expectedStatuses ...string) (providerModel.Instance, error) {
	var currentTask adminModel.Task
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("id", "status").Where("id = ?", taskID).First(&currentTask).Error; err != nil {
		return providerModel.Instance{}, err
	}
	allowed := false
	for _, status := range allowedTaskStatuses {
		if currentTask.Status == status {
			allowed = true
			break
		}
	}
	if !allowed {
		return providerModel.Instance{}, errLifecycleTaskCancelled
	}

	var currentInstance providerModel.Instance
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ?", instanceID).First(&currentInstance).Error; err != nil {
		return providerModel.Instance{}, err
	}
	for _, expected := range expectedStatuses {
		if currentInstance.Status == expected {
			return currentInstance, nil
		}
	}
	return providerModel.Instance{}, fmt.Errorf("实例状态已变化，当前状态：%s", currentInstance.Status)
}

func updateLifecycleResult(taskID, instanceID uint, updates map[string]interface{}, expectedStatuses ...string) error {
	return global.GetDB().Transaction(func(tx *gorm.DB) error {
		currentInstance, err := lockLifecycleResultAndInstance(tx, taskID, instanceID, expectedStatuses...)
		if err != nil {
			return err
		}
		return tx.Model(&currentInstance).Updates(updates).Error
	})
}

func updateLifecycleStateWhileRunning(taskID, instanceID uint, updates map[string]interface{}, expectedStatuses ...string) error {
	return global.GetDB().Transaction(func(tx *gorm.DB) error {
		currentInstance, err := lockLifecycleTaskAndInstance(tx, taskID, instanceID, expectedStatuses...)
		if err != nil {
			return err
		}
		return tx.Model(&currentInstance).Updates(updates).Error
	})
}

func markStartFailureIfTaskRunning(taskID, instanceID uint) error {
	return global.GetDB().Transaction(func(tx *gorm.DB) error {
		currentInstance, err := lockLifecycleTaskAndInstance(tx, taskID, instanceID, "starting", "creating")
		if err != nil {
			return err
		}
		return tx.Model(&currentInstance).Update("status", "stopped").Error
	})
}

// executeStartInstanceTask 执行启动实例任务
func (s *TaskService) executeStartInstanceTask(ctx context.Context, task *adminModel.Task) error {
	// 初始化进度 (5%)
	s.updateTaskProgress(task.ID, 5, "step.parseTaskData")

	// 解析任务数据
	var taskReq adminModel.InstanceOperationTaskRequest
	if err := json.Unmarshal([]byte(task.TaskData), &taskReq); err != nil {
		global.APP_LOG.Error("解析启动任务数据失败",
			zap.Uint("taskId", task.ID),
			zap.String("taskData", task.TaskData),
			zap.Error(err))
		return fmt.Errorf("解析任务数据失败: %v", err)
	}

	// 更新进度 (15%)
	s.updateTaskProgress(task.ID, 15, "step.getInstanceInfo")

	// 获取实例信息
	var instance providerModel.Instance
	if err := global.GetDB().First(&instance, taskReq.InstanceId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("实例不存在")
		}
		return fmt.Errorf("获取实例信息失败: %v", err)
	}

	// 验证实例所有权
	if instance.UserID != task.UserID {
		return fmt.Errorf("无权限操作此实例")
	}

	// 更新进度 (25%)
	s.updateTaskProgress(task.ID, 25, "step.getProviderConfig")

	// 获取Provider配置
	var provider providerModel.Provider
	if err := global.GetDB().First(&provider, instance.ProviderID).Error; err != nil {
		return fmt.Errorf("获取Provider配置失败: %v", err)
	}

	// 复制副本避免共享状态，立即创建Provider字段的本地副本
	localProviderID := provider.ID
	localProviderName := provider.Name

	// 更新进度 (40%)
	s.updateTaskProgress(task.ID, 40, "step.connectProvider")

	// 更新进度 (50%)
	s.updateTaskProgress(task.ID, 50, "step.startingInstance")

	// 调用Provider启动实例
	providerApiService := &provider2.ProviderApiService{}
	providerInstanceID := providerInstanceIdentifier(instance)
	var startErr error
	if taskReq.Recovery {
		identity := providerCore.RecoveryInstanceIdentity{
			Node: taskReq.RecoveryNode, ID: taskReq.RecoveryInstanceID, Type: taskReq.RecoveryInstanceType,
		}
		startErr = providerApiService.StartInstanceByProviderIDForRecovery(ctx, localProviderID, identity)
	} else {
		startErr = providerApiService.StartInstanceByProviderID(ctx, localProviderID, providerInstanceID)
	}
	if err := startErr; err != nil {
		global.APP_LOG.Error("Provider启动实例失败",
			zap.Uint("taskId", task.ID),
			zap.String("instanceName", instance.Name),
			zap.String("providerInstanceId", providerInstanceID),
			zap.String("provider", localProviderName),
			zap.Error(err))

		// Preserve the intent recorded when the task was queued. This also keeps
		// automatic traffic/expiry recovery tasks eligible for a later retry;
		// explicit cancellation is handled by the cancellation cleanup path. The
		// task-row lock prevents a late provider error from racing that cleanup.
		if stateErr := markStartFailureIfTaskRunning(task.ID, instance.ID); stateErr != nil &&
			!errors.Is(stateErr, errLifecycleTaskCancelled) {
			global.APP_LOG.Debug("启动失败状态未写回，实例状态已变化",
				zap.Uint("task_id", task.ID), zap.Uint("instance_id", instance.ID), zap.Error(stateErr))
		}
		return fmt.Errorf("启动实例失败: %v", err)
	}

	// 更新进度 (70%)
	s.updateTaskProgress(task.ID, 70, "step.verifyingStart")

	// 更新进度 (80%)
	s.updateTaskProgress(task.ID, 80, "step.updatingInstanceStatus")

	// 在事务中更新实例状态并确认配额（如果需要）
	err := global.GetDB().Transaction(func(tx *gorm.DB) error {
		currentInstance, err := lockLifecycleResultAndInstance(tx, task.ID, instance.ID, "starting", "creating")
		if err != nil {
			return fmt.Errorf("启动任务未获准写回实例状态: %w", err)
		}

		wasCreating := currentInstance.Status == "creating"

		// A successfully executed start is explicit controller intent as well as
		// a runtime fact, so a later node reboot may safely recover it.
		if err := tx.Model(&currentInstance).Updates(map[string]interface{}{
			"status":        "running",
			"desired_state": providerModel.InstanceDesiredStateRunning,
		}).Error; err != nil {
			return fmt.Errorf("更新实例状态失败: %v", err)
		}

		// 如果实例之前是 creating 状态，需要将 pending_quota 转为 used_quota
		if wasCreating {
			quotaService := resources.NewQuotaService()
			resourceUsage := resources.ResourceUsage{
				CPU:       instance.CPU,
				Memory:    instance.Memory,
				Disk:      instance.Disk,
				Bandwidth: instance.Bandwidth,
			}
			if err := quotaService.ConfirmPendingQuota(tx, instance.UserID, resourceUsage); err != nil {
				global.APP_LOG.Warn("确认配额失败，继续启动流程",
					zap.Uint("instanceId", instance.ID),
					zap.Error(err))
				// 不阻止启动流程
			}
		}

		return nil
	})

	if err != nil {
		global.APP_LOG.Error("更新实例状态和配额失败", zap.Error(err))
		return err
	}

	// 更新进度 (90%)
	s.updateTaskProgress(task.ID, 90, "step.initMonitoring")

	// 实例启动成功后，异步初始化流量监控和流量同步
	s.wg.Add(1)
	go func(taskCtx context.Context, instanceID uint, taskID uint) {
		defer s.wg.Done()
		defer s.contextManager.Delete(taskID)
		defer func() {
			if r := recover(); r != nil {
				global.APP_LOG.Error("启动实例后处理任务发生panic",
					zap.Uint("instanceId", instanceID),
					zap.Any("panic", r))
				stateManager := GetTaskStateManager()
				if err := stateManager.CompleteMainTask(taskID, true, "实例启动成功，但部分监控服务初始化失败", nil); err != nil {
					global.APP_LOG.Error("完成任务失败", zap.Uint("taskId", taskID), zap.Error(err))
				}
			}
		}()

		// 使用服务级别的context和可取消的等待，避免goroutine泄漏
		waitCtx, waitCancel := context.WithTimeout(taskCtx, 30*time.Second)

		select {
		case <-waitCtx.Done():
			waitCancel()
			// 检查是服务关闭还是正常超时
			if taskCtx.Err() != nil {
				// 服务正在关闭
				global.APP_LOG.Debug("启动实例后处理被服务关闭中断",
					zap.Uint("instanceId", instanceID),
					zap.Uint("taskId", taskID))
				stateManager := GetTaskStateManager()
				_ = stateManager.CompleteMainTask(taskID, false, "任务已取消", nil)
				return
			}
		case <-taskCtx.Done():
			waitCancel()
			global.APP_LOG.Debug("启动实例后处理被服务关闭中断",
				zap.Uint("instanceId", instanceID),
				zap.Uint("taskId", taskID))
			stateManager := GetTaskStateManager()
			_ = stateManager.CompleteMainTask(taskID, false, "任务已取消", nil)
			return
		}
		// 正常超时，继续执行

		// A provider-reboot batch can contain hundreds of starts. Its
		// authoritative recovery worker performs one provider-level address,
		// controller-port, and Agent replay after all starts settle. Do not turn
		// that batch into per-instance SSH/Agent interface detection or monitor
		// registration from this asynchronous post-start handler.
		if taskReq.Recovery {
			s.updateTaskProgress(taskID, 92, "step.initTrafficMonitor")
			agentLifecycle.ScheduleProviderRecoveryRuntimeNetworkRefresh(global.GetDB(), instance.ProviderID)
			stateManager := GetTaskStateManager()
			if err := stateManager.CompleteMainTask(taskID, true, "实例恢复启动成功，节点级网络同步已排队", nil); err != nil {
				global.APP_LOG.Error("完成恢复启动任务失败", zap.Uint("taskId", taskID), zap.Error(err))
			}
			return
		}

		// 更新进度（从主任务的90%继续，不重复更新90%）
		s.updateTaskProgress(taskID, 92, "step.initTrafficMonitor")

		// 检查Provider是否启用流量统计
		var dbProvider providerModel.Provider
		trafficEnabled := false
		if err := global.GetDB().Where("id = ?", instance.ProviderID).First(&dbProvider).Error; err == nil {
			trafficEnabled = dbProvider.EnableTrafficControl
		}

		// 使用统一的流量监控管理器
		pmacctCtx, pmacctCancel := context.WithTimeout(taskCtx, 2*time.Minute)
		defer pmacctCancel()
		trafficMonitorManager := traffic_monitor.GetManager()
		pmacctSuccess := true
		if pmacctErr := trafficMonitorManager.AttachMonitor(pmacctCtx, instanceID); pmacctErr != nil {
			if trafficEnabled {
				global.APP_LOG.Warn("启动实例后初始化流量监控失败",
					zap.Uint("instanceId", instanceID),
					zap.Error(pmacctErr))
			} else {
				global.APP_LOG.Debug("Provider未启用流量统计，跳过pmacct监控初始化",
					zap.Uint("instanceId", instanceID),
					zap.Uint("providerId", instance.ProviderID))
			}
			pmacctSuccess = false
		} else {
			global.APP_LOG.Debug("启动实例后pmacct监控初始化成功",
				zap.Uint("instanceId", instanceID))
		}

		// Agent监控：无论是否启用流量监控，都尝试注册Agent监控以记录网络接口
		agentCtx, agentCancel := context.WithTimeout(taskCtx, 2*time.Minute)
		agentLifecycle.OnInstanceStarted(agentCtx, global.GetDB(), instanceID)
		agentCancel()

		// 更新进度
		s.updateTaskProgress(taskID, 95, "step.syncTrafficData")

		// 实例启动后同步流量数据（仅在流量统计启用且初始化成功时）
		if pmacctSuccess && trafficEnabled {
			syncTrigger := traffic.NewSyncTriggerService()
			syncTrigger.TriggerInstanceTrafficSync(instanceID, "实例启动后同步")
		}

		// 标记任务完成
		completionMessage := "实例启动成功"
		if !pmacctSuccess && trafficEnabled {
			completionMessage = "实例启动成功，但pmacct监控初始化失败"
		}
		stateManager := GetTaskStateManager()
		if err := stateManager.CompleteMainTask(taskID, true, completionMessage, nil); err != nil {
			global.APP_LOG.Error("完成任务失败", zap.Uint("taskId", taskID), zap.Error(err))
		}

		global.APP_LOG.Debug("启动实例后处理任务完成",
			zap.Uint("instanceId", instanceID),
			zap.Bool("pmacctSuccess", pmacctSuccess))
	}(ctx, instance.ID, task.ID)

	global.APP_LOG.Info("用户实例启动操作成功",
		zap.Uint("taskId", task.ID),
		zap.Uint("instanceId", instance.ID),
		zap.String("instanceName", instance.Name),
		zap.Uint("userId", instance.UserID))

	return interfaces.ErrAsyncCompletion
}

// executeStopInstanceTask 执行停止实例任务
func (s *TaskService) executeStopInstanceTask(ctx context.Context, task *adminModel.Task) error {
	// 初始化进度 (5%)
	s.updateTaskProgress(task.ID, 5, "step.parseTaskData")

	// 解析任务数据
	var taskReq adminModel.InstanceOperationTaskRequest
	if err := json.Unmarshal([]byte(task.TaskData), &taskReq); err != nil {
		global.APP_LOG.Error("解析停止任务数据失败",
			zap.Uint("taskId", task.ID),
			zap.String("taskData", task.TaskData),
			zap.Error(err))
		return fmt.Errorf("解析任务数据失败: %v", err)
	}

	// 更新进度 (15%)
	s.updateTaskProgress(task.ID, 15, "step.getInstanceInfo")

	// 获取实例信息
	var instance providerModel.Instance
	if err := global.GetDB().First(&instance, taskReq.InstanceId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("实例不存在")
		}
		return fmt.Errorf("获取实例信息失败: %v", err)
	}

	// 验证实例所有权
	if instance.UserID != task.UserID {
		return fmt.Errorf("无权限操作此实例")
	}

	// 更新进度 (25%)
	s.updateTaskProgress(task.ID, 25, "step.getProviderConfig")

	// 获取Provider配置
	var provider providerModel.Provider
	if err := global.GetDB().First(&provider, instance.ProviderID).Error; err != nil {
		return fmt.Errorf("获取Provider配置失败: %v", err)
	}

	// 复制副本避免共享状态，立即创建Provider字段的本地副本
	localProviderID := provider.ID
	localProviderName := provider.Name

	// 更新进度 (35%)
	s.updateTaskProgress(task.ID, 35, "step.syncTrafficData")

	if err := trafficfinal.Collect(ctx, instance.ID); err != nil {
		// Stopping must remain possible when monitoring is unavailable.
		global.APP_LOG.Warn("操作前流量采集失败，保留监控记录供后续同步", zap.Uint("instanceId", instance.ID), zap.Error(err))
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// 更新进度 (60%)
	s.updateTaskProgress(task.ID, 60, "step.stoppingInstance")

	// 调用Provider停止实例
	providerApiService := &provider2.ProviderApiService{}
	providerInstanceID := providerInstanceIdentifier(instance)
	if err := providerApiService.StopInstanceByProviderID(ctx, localProviderID, providerInstanceID); err != nil {
		global.APP_LOG.Error("Provider停止实例失败",
			zap.Uint("taskId", task.ID),
			zap.String("instanceName", instance.Name),
			zap.String("providerInstanceId", providerInstanceID),
			zap.String("provider", localProviderName),
			zap.Error(err))

		// 更新实例状态为停止失败
		if stateErr := updateLifecycleStateWhileRunning(task.ID, instance.ID, map[string]interface{}{"status": "error"}, "stopping"); stateErr != nil &&
			!errors.Is(stateErr, errLifecycleTaskCancelled) {
			global.APP_LOG.Debug("停止失败状态未写回，实例状态已变化",
				zap.Uint("task_id", task.ID), zap.Uint("instance_id", instance.ID), zap.Error(stateErr))
		}
		return fmt.Errorf("停止实例失败: %v", err)
	}

	// 更新进度 (80%)
	s.updateTaskProgress(task.ID, 80, "step.verifyingStop")

	// 更新进度 (90%)
	s.updateTaskProgress(task.ID, 90, "step.updatingInstanceStatus")

	if err := updateLifecycleResult(task.ID, instance.ID, map[string]interface{}{"status": "stopped"}, "stopping"); err != nil {
		global.APP_LOG.Error("更新实例状态失败", zap.Error(err))
		return fmt.Errorf("更新实例状态失败: %v", err)
	}

	// 标记任务完成
	stateManager := GetTaskStateManager()
	if err := stateManager.CompleteMainTask(task.ID, true, "实例停止成功", nil); err != nil {
		global.APP_LOG.Error("完成任务失败", zap.Uint("taskId", task.ID), zap.Error(err))
	}

	global.APP_LOG.Info("用户实例停止成功",
		zap.Uint("taskId", task.ID),
		zap.Uint("instanceId", instance.ID),
		zap.String("instanceName", instance.Name),
		zap.Uint("userId", instance.UserID))

	return nil
}

// executeRestartInstanceTask 执行重启实例任务
func (s *TaskService) executeRestartInstanceTask(ctx context.Context, task *adminModel.Task) error {
	// 初始化进度 (5%)
	s.updateTaskProgress(task.ID, 5, "step.parseTaskData")

	// 解析任务数据
	var taskReq adminModel.InstanceOperationTaskRequest
	if err := json.Unmarshal([]byte(task.TaskData), &taskReq); err != nil {
		global.APP_LOG.Error("解析重启任务数据失败",
			zap.Uint("taskId", task.ID),
			zap.String("taskData", task.TaskData),
			zap.Error(err))
		return fmt.Errorf("解析任务数据失败: %v", err)
	}

	// 更新进度 (12%)
	s.updateTaskProgress(task.ID, 12, "step.getInstanceInfo")

	// 获取实例信息
	var instance providerModel.Instance
	if err := global.GetDB().First(&instance, taskReq.InstanceId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("实例不存在")
		}
		return fmt.Errorf("获取实例信息失败: %v", err)
	}

	// 验证实例所有权
	if instance.UserID != task.UserID {
		return fmt.Errorf("无权限操作此实例")
	}

	// 更新进度 (20%)
	s.updateTaskProgress(task.ID, 20, "step.getProviderConfig")

	// 获取Provider配置
	var provider providerModel.Provider
	if err := global.GetDB().First(&provider, instance.ProviderID).Error; err != nil {
		return fmt.Errorf("获取Provider配置失败: %v", err)
	}

	// 复制副本避免共享状态，立即创建Provider字段的本地副本
	localProviderID := provider.ID
	localProviderName := provider.Name

	// 更新进度 (28%)
	s.updateTaskProgress(task.ID, 28, "step.syncTrafficData")

	if err := trafficfinal.Collect(ctx, instance.ID); err != nil {
		// Stopping must remain possible when monitoring is unavailable.
		global.APP_LOG.Warn("操作前流量采集失败，保留监控记录供后续同步", zap.Uint("instanceId", instance.ID), zap.Error(err))
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// 更新进度 (45%)
	s.updateTaskProgress(task.ID, 45, "step.restartingInstance")

	// 调用Provider重启实例
	providerApiService := &provider2.ProviderApiService{}
	providerInstanceID := providerInstanceIdentifier(instance)
	if err := providerApiService.RestartInstanceByProviderID(ctx, localProviderID, providerInstanceID); err != nil {
		global.APP_LOG.Error("Provider重启实例失败",
			zap.Uint("taskId", task.ID),
			zap.String("instanceName", instance.Name),
			zap.String("providerInstanceId", providerInstanceID),
			zap.String("provider", localProviderName),
			zap.Error(err))

		if stateErr := updateLifecycleStateWhileRunning(task.ID, instance.ID, map[string]interface{}{"status": "running"}, "restarting"); stateErr != nil &&
			!errors.Is(stateErr, errLifecycleTaskCancelled) {
			global.APP_LOG.Debug("重启失败状态未写回，实例状态已变化",
				zap.Uint("task_id", task.ID), zap.Uint("instance_id", instance.ID), zap.Error(stateErr))
		}
		return fmt.Errorf("重启实例失败: %v", err)
	}

	// 更新进度 (65%)
	s.updateTaskProgress(task.ID, 65, "step.verifyingRestart")

	// 更新进度 (75%)
	s.updateTaskProgress(task.ID, 75, "step.updatingInstanceStatus")

	// 在事务中更新实例状态并确认配额（如果需要）
	err := global.GetDB().Transaction(func(tx *gorm.DB) error {
		currentInstance, err := lockLifecycleResultAndInstance(tx, task.ID, instance.ID, "restarting")
		if err != nil {
			return fmt.Errorf("重启任务未获准写回实例状态: %w", err)
		}

		wasCreating := currentInstance.Status == "creating"

		// A successful restart also reaffirms that this instance is expected to
		// remain running after a provider-side restart.
		if err := tx.Model(&currentInstance).Updates(map[string]interface{}{
			"status":        "running",
			"desired_state": providerModel.InstanceDesiredStateRunning,
		}).Error; err != nil {
			return fmt.Errorf("更新实例状态失败: %v", err)
		}

		// 如果实例之前是 creating 状态，需要将 pending_quota 转为 used_quota
		if wasCreating {
			quotaService := resources.NewQuotaService()
			resourceUsage := resources.ResourceUsage{
				CPU:       instance.CPU,
				Memory:    instance.Memory,
				Disk:      instance.Disk,
				Bandwidth: instance.Bandwidth,
			}
			if err := quotaService.ConfirmPendingQuota(tx, instance.UserID, resourceUsage); err != nil {
				global.APP_LOG.Warn("确认配额失败，继续重启流程",
					zap.Uint("instanceId", instance.ID),
					zap.Error(err))
				// 不阻止重启流程
			}
		}

		return nil
	})

	if err != nil {
		global.APP_LOG.Error("更新实例状态和配额失败", zap.Error(err))
		return err
	}

	// 更新进度 (80%)
	s.updateTaskProgress(task.ID, 80, "step.reinitMonitoring")

	// 实例重启成功后，异步重新初始化流量监控
	s.wg.Add(1)
	go func(taskCtx context.Context, instanceID uint, taskID uint) {
		defer s.wg.Done()
		defer s.contextManager.Delete(taskID)
		defer func() {
			if r := recover(); r != nil {
				global.APP_LOG.Error("重启实例后处理任务发生panic",
					zap.Uint("instanceId", instanceID),
					zap.Any("panic", r))
				stateManager := GetTaskStateManager()
				if err := stateManager.CompleteMainTask(taskID, true, "实例重启成功，但部分监控服务初始化失败", nil); err != nil {
					global.APP_LOG.Error("完成任务失败", zap.Uint("taskId", taskID), zap.Error(err))
				}
			}
		}()

		// 使用服务级别的context和可取消的等待，避免goroutine泄漏
		waitCtx, waitCancel := context.WithTimeout(taskCtx, 30*time.Second)

		select {
		case <-waitCtx.Done():
			waitCancel()
			// 检查是服务关闭还是正常超时
			if taskCtx.Err() != nil {
				// 服务正在关闭
				global.APP_LOG.Debug("重启实例后处理被服务关闭中断",
					zap.Uint("instanceId", instanceID),
					zap.Uint("taskId", taskID))
				stateManager := GetTaskStateManager()
				_ = stateManager.CompleteMainTask(taskID, false, "任务已取消", nil)
				return
			}
		case <-taskCtx.Done():
			waitCancel()
			global.APP_LOG.Debug("重启实例后处理被服务关闭中断",
				zap.Uint("instanceId", instanceID),
				zap.Uint("taskId", taskID))
			stateManager := GetTaskStateManager()
			_ = stateManager.CompleteMainTask(taskID, false, "任务已取消", nil)
			return
		}
		// 正常超时，继续执行

		// 更新进度
		s.updateTaskProgress(taskID, 90, "step.reinitTrafficMonitor")

		// 检查Provider是否启用流量统计
		var dbProvider providerModel.Provider
		trafficEnabled := false
		if err := global.GetDB().Where("id = ?", instance.ProviderID).First(&dbProvider).Error; err == nil {
			trafficEnabled = dbProvider.EnableTrafficControl
		}

		// 使用统一的流量监控管理器
		pmacctCtx, pmacctCancel := context.WithTimeout(taskCtx, 2*time.Minute)
		defer pmacctCancel()
		trafficMonitorManager := traffic_monitor.GetManager()
		pmacctSuccess := true
		if pmacctErr := trafficMonitorManager.AttachMonitor(pmacctCtx, instanceID); pmacctErr != nil {
			if trafficEnabled {
				global.APP_LOG.Warn("重启实例后重新初始化流量监控失败",
					zap.Uint("instanceId", instanceID),
					zap.Error(pmacctErr))
			} else {
				global.APP_LOG.Debug("Provider未启用流量统计，跳过pmacct监控初始化",
					zap.Uint("instanceId", instanceID),
					zap.Uint("providerId", instance.ProviderID))
			}
			pmacctSuccess = false
		} else {
			global.APP_LOG.Debug("重启实例后pmacct监控重新初始化成功",
				zap.Uint("instanceId", instanceID))
		}

		// Agent监控：重启后重新检测接口
		agentCtx, agentCancel := context.WithTimeout(taskCtx, 2*time.Minute)
		agentLifecycle.OnInstanceStarted(agentCtx, global.GetDB(), instanceID)
		agentCancel()

		// 更新进度
		s.updateTaskProgress(taskID, 95, "step.finalSyncTrafficData")

		// 重启后同步流量数据（仅在流量统计启用且初始化成功时）
		if pmacctSuccess && trafficEnabled {
			syncTrigger := traffic.NewSyncTriggerService()
			syncTrigger.TriggerInstanceTrafficSync(instanceID, "实例重启后同步")
		}

		// 标记任务完成
		completionMessage := "实例重启成功"
		if !pmacctSuccess && trafficEnabled {
			completionMessage = "实例重启成功，但pmacct监控重新初始化失败"
		}
		stateManager := GetTaskStateManager()
		if err := stateManager.CompleteMainTask(taskID, true, completionMessage, nil); err != nil {
			global.APP_LOG.Error("完成任务失败", zap.Uint("taskId", taskID), zap.Error(err))
		}

		global.APP_LOG.Debug("重启实例后处理任务完成",
			zap.Uint("instanceId", instanceID),
			zap.Bool("pmacctSuccess", pmacctSuccess))
	}(ctx, instance.ID, task.ID)

	global.APP_LOG.Info("用户实例重启操作成功",
		zap.Uint("taskId", task.ID),
		zap.Uint("instanceId", instance.ID),
		zap.String("instanceName", instance.Name),
		zap.Uint("userId", instance.UserID))

	return interfaces.ErrAsyncCompletion
}

// executeResetPasswordTask 执行重置实例密码任务
func (s *TaskService) executeResetPasswordTask(ctx context.Context, task *adminModel.Task) error {
	// 初始化进度
	// 初始化进度 (5%)
	s.updateTaskProgress(task.ID, 5, "step.parseTaskData")

	// 解析任务数据
	var taskReq adminModel.ResetPasswordTaskRequest
	if err := json.Unmarshal([]byte(task.TaskData), &taskReq); err != nil {
		global.APP_LOG.Error("解析重置密码任务数据失败",
			zap.Uint("taskId", task.ID),
			zap.String("taskData", task.TaskData),
			zap.Error(err))
		return fmt.Errorf("解析任务数据失败: %v", err)
	}

	// 更新进度 (15%)
	s.updateTaskProgress(task.ID, 15, "step.getInstanceInfo")

	// 获取实例信息
	var instance providerModel.Instance
	if err := global.GetDB().First(&instance, taskReq.InstanceId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("实例不存在")
		}
		return fmt.Errorf("获取实例信息失败: %v", err)
	}

	// 验证实例所有权
	if instance.UserID != task.UserID {
		return fmt.Errorf("无权限操作此实例")
	}
	if instance.UsesWindowsLogin() {
		return fmt.Errorf("请通过网页控制台在 Windows 内更改本地账户密码")
	}

	// 更新进度 (25%)
	s.updateTaskProgress(task.ID, 25, "step.verifyingInstanceStatus")

	// 检查实例状态
	if instance.Status != "running" {
		return fmt.Errorf("只有运行中的实例才能重置密码")
	}

	// 更新进度 (35%)
	s.updateTaskProgress(task.ID, 35, "step.generatingPassword")

	// 生成新密码
	newPassword := utils.GenerateStrongPassword(12)

	global.APP_LOG.Info("开始重置实例密码",
		zap.Uint("taskId", task.ID),
		zap.Uint("instanceId", instance.ID),
		zap.String("instanceName", instance.Name),
		zap.Uint("userId", instance.UserID))

	// 更新进度
	s.updateTaskProgress(task.ID, 50, "step.settingPassword")

	// 通过Provider重置实例密码
	providerService := provider2.GetProviderService()
	maxRetries := 3
	var lastErr error
	passwordSetSuccess := false

	for attempt := 1; attempt <= maxRetries; attempt++ {
		if attempt > 1 {
			s.updateTaskProgress(task.ID, 50+attempt*10, fmt.Sprintf("step.settingPasswordRetry:%d", attempt))
		}

		providerInstanceID := providerInstanceIdentifier(instance)
		err := providerService.SetInstancePassword(ctx, instance.ProviderID, providerInstanceID, newPassword, instance.Password)
		if err != nil {
			lastErr = err
			global.APP_LOG.Warn("重置实例密码失败，准备重试",
				zap.Uint("taskId", task.ID),
				zap.Uint("instanceId", instance.ID),
				zap.String("instanceName", instance.Name),
				zap.String("providerInstanceId", providerInstanceID),
				zap.Int("attempt", attempt),
				zap.Int("maxRetries", maxRetries),
				zap.Error(err))
			if attempt < maxRetries {
				timer := time.NewTimer(5 * time.Second)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					return fmt.Errorf("任务已取消")
				}
				timer.Stop()
			}
		} else {
			passwordSetSuccess = true
			break
		}
	}

	if !passwordSetSuccess {
		global.APP_LOG.Error("重置实例密码最终失败",
			zap.Uint("taskId", task.ID),
			zap.Uint("instanceId", instance.ID),
			zap.String("instanceName", instance.Name),
			zap.Error(lastErr))
		return fmt.Errorf("重置密码失败: %v", lastErr)
	}

	// 更新进度
	s.updateTaskProgress(task.ID, 90, "step.updatingDatabase")

	// 更新数据库中的密码
	err := global.GetDB().Model(&instance).Update("password", newPassword).Error
	if err != nil {
		global.APP_LOG.Error("更新实例密码到数据库失败",
			zap.Uint("taskId", task.ID),
			zap.Uint("instanceId", instance.ID),
			zap.Error(err))
	}

	// 将新密码存储到任务结果中
	taskResult := map[string]interface{}{
		"instanceId":  instance.ID,
		"providerId":  instance.ProviderID,
		"newPassword": newPassword,
		"resetTime":   time.Now().Unix(),
	}
	taskResultJSON, _ := json.Marshal(taskResult)
	global.GetDB().Model(task).Update("task_data", string(taskResultJSON))

	// 标记任务完成
	stateManager := GetTaskStateManager()
	if err := stateManager.CompleteMainTask(task.ID, true, "密码重置成功", taskResult); err != nil {
		global.APP_LOG.Error("完成任务失败", zap.Uint("taskId", task.ID), zap.Error(err))
	}

	global.APP_LOG.Info("实例密码重置成功",
		zap.Uint("taskId", task.ID),
		zap.Uint("instanceId", instance.ID),
		zap.String("instanceName", instance.Name),
		zap.Uint("userId", instance.UserID))

	return nil
}
