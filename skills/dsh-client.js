window.__ModuleLoader__.load({
  id: 'dsh-plugin-oneclickvirt',
  factory(require) {
    const React = require('react'), h = React.createElement
    const releaseVersion = /* OCV_RELEASE */ 'v20261231-232647'
    const packageVersion = releaseVersion.replace(/^v(\d{8})-(\d{2})(\d{2})(\d{2})$/, (_match, date, hour, minute, second) => date + '.' + Number(hour + minute + second) + '.0')
    const compareVersions = (left, right) => {
      const parse = value => {
        const match = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$/.exec(value)
        return match && { core: match.slice(1, 4).map(Number), pre: match[4]?.split('.') }
      }
      const a = parse(left), b = parse(right)
      if (!a || !b) return null
      for (let index = 0; index < 3; index++) if (a.core[index] !== b.core[index]) return a.core[index] > b.core[index] ? 1 : -1
      if (!a.pre && !b.pre) return 0
      if (!a.pre) return 1
      if (!b.pre) return -1
      for (let index = 0; index < Math.max(a.pre.length, b.pre.length); index++) {
        if (a.pre[index] === undefined) return -1
        if (b.pre[index] === undefined) return 1
        if (a.pre[index] === b.pre[index]) continue
        const an = /^(0|[1-9]\d*)$/.test(a.pre[index]), bn = /^(0|[1-9]\d*)$/.test(b.pre[index])
        if (an && bn) return Number(a.pre[index]) > Number(b.pre[index]) ? 1 : -1
        if (an !== bn) return an ? -1 : 1
        return a.pre[index] > b.pre[index] ? 1 : -1
      }
      return 0
    }
    const dictionaries = /* OCV_LOCALES */ {"en":{"meta":{"title":"OneClickVirt","description":"Manage VMs, containers and nodes from DeepSeek Harness."},"panel":"OneClickVirt","subtitle":"Your virtual infrastructure, within reach","overview":"Overview","instances":"Instances","create":"Create instance","providers":"Nodes","tasks":"Tasks","settings":"Plugin settings","notConnected":"Not signed in","login":"Sign in","logout":"Sign out","address":"Deployment URL","loginMode":"Sign-in method","passwordLogin":"Username and password","tokenLogin":"API token","username":"Username","password":"Password","apiToken":"API token","captcha":"Load / refresh captcha","captchaCode":"Captcha (if required)","remember":"Remember sign-in","rememberHint":"Password sign-in creates a permanent API token for this device and revokes it on sign-out. An existing token is saved without changing its expiry and is not revoked. Passwords are never saved. If the account token limit is reached, use an existing token or turn this off.","allowHTTP":"Allow unencrypted HTTP for this deployment (credentials travel without encryption)","revokeWarning":"Local sign-in was cleared, but the device token could not be revoked. Remove the DSH token in the platform Profile → API Tokens.","retryLogin":"The saved login could not be verified. Check connectivity and retry.","retry":"Retry connection","loading":"Loading…","working":"Working…","previous":"Previous","next":"Next","empty":"Nothing to display yet","saved":"Saved","submitted":"Submitted. Check Tasks and the instance state to confirm completion.","selectImage":"Choose an image from the selected node catalog.","name":"Name","cpu":"CPU cores","memory":"Memory (MB)","disk":"Disk (GB)","bandwidth":"Bandwidth (Mbps)","user_id":"Owner user ID (optional)","description":"Description","search":"Search original name","originalName":"Original instance name","status":"Status","refresh":"Refresh","rawData":"Raw troubleshooting data","openConsole":"Open console","consoleUnavailable":"No browser console is available for this instance.","consoleTicketHint":"This embedded console uses a short-lived, instance-scoped access ticket. The ticket stays in this panel and is not sent to chat.","unknown":"Unknown","yes":"Yes","no":"No","fields":{"id":"ID","name":"Name","alias":"Display alias","status":"Status","healthy":"Healthy","cpu":"CPU cores","memory":"Memory (MB)","disk":"Disk (MB)","cpuUsage":"CPU usage","memoryUsage":"Memory usage","ipAddress":"IP address","publicIP":"Public IP","providerName":"Node","providerType":"Node type","architecture":"Architecture","osType":"Operating system","osVersion":"OS version","total":"Total","running":"Running","stopped":"Stopped","progress":"Progress","statusMessage":"Task message","errorMessage":"Error","taskType":"Task type","type":"Type","createdAt":"Created","updatedAt":"Updated","message":"Message","available":"Available","reason":"Reason","statistics":"Statistics","totalUsers":"Total users","totalProviders":"Total nodes","totalVMs":"Virtual machines","totalContainers":"Containers","activeUsers":"Active users","totalInstances":"Total instances","runningInstances":"Running instances","activeProviders":"Active nodes","totalCpuCores":"Total CPU cores","usedCpuCores":"Used CPU cores","totalMemoryMB":"Total memory (MB)","usedMemoryMB":"Used memory (MB)","totalDiskMB":"Total disk (MB)","usedDiskMB":"Used disk (MB)","systemStatus":"Controller status","uptime":"Uptime","diskUsage":"Disk usage","instances":"Instances","containers":"Containers","vms":"Virtual machines","recentInstances":"Recent instances","recentUsers":"Recent users","user":"User","usedQuota":"Used quota","totalQuota":"Total quota","currentInstances":"Current instances","maxInstances":"Instance limit","maxCpu":"CPU limit","maxMemory":"Memory limit (MB)","maxDisk":"Disk limit (MB)","maxSnapshots":"Snapshot slots","usedSnapshots":"Used snapshots","remainingSnapshots":"Remaining snapshots","providerId":"Node ID","instanceId":"Instance ID","userId":"User ID","image":"Image","networkType":"Network type","ipv6Address":"IPv6 address","publicIPv6":"Public IPv6","privateIP":"Private IP","sshPort":"SSH port","username":"Username","region":"Region","country":"Country","city":"City","healthStatus":"Health","agentRuntimeStatus":"Agent","runningTasksCount":"Running tasks","allocatedCpuCores":"Allocated CPU cores","allocatedMemory":"Allocated memory (MB)","allocatedDisk":"Allocated disk (MB)","usedTraffic":"Traffic used (MB)","error":"Error","frozenReason":"Freeze reason","overview":"Overview","resourceUsage":"Resource usage","quota":"Quota","instanceName":"Instance","instanceType":"Instance type","userName":"Owner","bandwidth":"Bandwidth (Mbps)","startedAt":"Started","completedAt":"Completed","expiresAt":"Expires","queuePosition":"Tasks ahead","estimatedWaitTime":"Wait (seconds)","remainingTime":"Remaining (seconds)","cancelReason":"Cancellation reason","hasSshMapping":"SSH forwarding","description":"Description","allowedNetworkTypes":"Additional networks","container_enabled":"Containers enabled","vm_enabled":"VMs enabled","containerEnabled":"Containers enabled","vmEnabled":"VMs enabled","availableContainerSlots":"Free container slots","availableVMSlots":"Free VM slots","instanceCount":"Instances","nodeCpuCores":"Node CPU cores","maxSnapshotsPerInstance":"Snapshot limit per instance","trafficOperationLockMessage":"Traffic limit","nodeMemoryTotal":"Node memory (MB)","nodeDiskTotal":"Node disk (MB)","currentContainerCount":"Current containers","currentVMCount":"Current VMs","availableCpuCores":"Available CPU cores","availableMemory":"Available memory (MB)","availableDisk":"Available disk (MB)","taskId":"Task ID","hostPort":"Host port","guestPort":"Guest port","protocol":"Protocol","title":"Title","remotePath":"Remote directory","workspaceRegistered":"Workspace registered","sizeBytes":"Size (bytes)","minMemoryMB":"Minimum memory (MB)","minDiskMB":"Minimum disk (MB)","minCpu":"Minimum CPU","enforcement":"Sandbox enforcement","registered":"Host registered","displayName":"Display name","bootWarning":"Boot compatibility"},"resources":"Resources","actions":"Actions","start":"Start","stop":"Stop","restart":"Restart","alias":"Display alias","delete":"Delete","provider":"Node","instanceType":"Instance type","container":"Container","vm":"Virtual machine","cgroupV1Note":"This archive uses an older systemd that fails to boot on cgroup v2-only hosts. Choose a host with cgroup v1 support or a newer image.","idroidDisplayTag":"No display in tests","idroidDisplayNote":"This tag produced no display in ARM64 boot tests. Choose iDroid v0.8 or later.","cgroupV1Tag":"Requires cgroup v1","imageImport":"Import","imageInit":"Initialization","imageBoot":"Boot","imageTimeouts":"Image time limits in seconds","imageMinimumMemory":"Minimum memory: {memory} MB.","imageMinimumDisk":"Minimum disk: {disk} MB.","resourceMinimumMismatch":"Selected resources do not meet the image minimums.","image":"Image","network":"Network type","createHint":"Images and specification IDs come from the selected node. Quotas, availability and permissions are still checked by OneClickVirt.","defaultNetwork":"Leave network type blank to use the platform default.","health":"Check health","metrics":"Monitoring","task":"Task","progress":"Progress","details":"Details","sidebar":"Show OneClickVirt in the sidebar","sidebarHint":"When hidden, reopen it from the sidebar More menu.","persistent":"Sign-in is saved on the DSH host","temporary":"Session-only sign-in","hostHint":"Credentials stay on the DSH host, in its credentials provider or a private plugin file. Browser storage contains only UI preferences and creation choices. Sign out before uninstalling to clear the saved login.","headless":"CLI / CI uses the same native tools. Set the two environment variables below on the DSH host; never paste credentials into chat.","version":"Plugin version","close":"Close","cancel":"Cancel","confirm":"Confirm operation","aliasHint":"Up to 128 characters. Clear to display the original name. Search and host identifiers keep using the original name.","deleteHint":"This permanently deletes the instance. Enter its exact original name to confirm.","diagnostics":"Diagnostics","logsHint":"The current API provides instance state and task errors; it does not expose guest logs.","restore":"Open OneClickVirt","installerStarted":"Installer started. Open the console to finish setup.","viewerReady":"Web console and guest display are ready.","taskHint":"Status refreshes every 10 seconds while this page is visible. An accepted task can still fail.","standaloneTitle":"OneClickVirt controller","standaloneHint":"This plugin only connects to a separately installed OneClickVirt controller. The controller must be installed and running before you can sign in, link the plugin or manage resources.","about":"About this project","aboutProject":"OneClickVirt","aboutDescription":"This DSH plugin connects to a separately installed OneClickVirt controller. The controller must be installed and running before sign-in, linking and management operations are available.","installation":"Installation guides","basicInstallation":"Basic installation","advancedInstallation":"Advanced installation","repositories":"Project repositories","githubRepository":"GitHub repository","cnbRepository":"CNB mirror","pluginUpdateAvailable":"A OneClickVirt plugin update is available","pluginUpdateVersions":"Current version {current}, latest version {latest}.","openPluginManager":"View update in DSH Plugin Manager","pluginUpdateCheckFailed":"The OneClickVirt plugin update check could not finish.","checkPluginUpdateAgain":"Check again","remoteSandbox":"Prepare DSH Remote workspace","remoteUnavailable":"DSH Remote unavailable","remoteUnavailableHint":"Enable Execution Host in DSH for native workspaces. Where available, dsh-remote also supports SSH mirrors. Refresh after enabling an extension.","remotePath":"Remote directory","remotePathHint":"Choose an existing absolute directory accessible to the SSH user.","remoteWorkspaceWarning":"DSH Remote creates a standby connection, a local mirror and a managed Host block in ~/.ssh/config. Use an SSH agent or explicitly allow the secure credential store to save the password for an already trusted host. This does not switch the active machine or chat.","createRemoteWorkspace":"Create remote workspace","remoteWorkspaceReady":"Workspace ready. Open it from the DSH workspace list to continue. The current chat was not switched.","steps":{"installerStarted":"Installer started. Open the console to finish setup.","viewerReady":"Web console and guest display are ready.","preparing":"Preparing instance","downloadingImage":"Downloading image","creatingInstance":"Creating instance","startingInstance":"Starting instance","configuringNetwork":"Configuring network","completed":"Completed","parseTaskData":"Parsing task data","getInstanceInfo":"Fetching instance info","getProviderConfig":"Fetching node configuration","getProviderInfo":"Fetching node info","connectProvider":"Connecting to node service","verifyingStart":"Instance started, verifying status","updatingInstanceStatus":"Updating instance status","initMonitoring":"Initializing monitoring service","initTrafficMonitor":"Initializing traffic monitor","syncTrafficData":"Syncing traffic data","finalSyncTrafficData":"Syncing latest traffic data","stoppingInstance":"Stopping instance","verifyingStop":"Instance stopped, verifying status","restartingInstance":"Restarting instance","verifyingRestart":"Instance restarted, verifying status","reinitMonitoring":"Reinitializing monitoring service","reinitTrafficMonitor":"Reinitializing traffic monitor","reinitMonitoringService":"Reinitializing monitoring","verifyingInstanceStatus":"Verifying instance status","generatingPassword":"Generating new password","settingPassword":"Setting new password","settingPasswordRetry":"Setting new password (attempt {n})","updatingDatabase":"Updating database records","preparingReset":"Preparing reset","deletingOldInstance":"Deleting old instance","cleaningOldData":"Cleaning old instance data","creatingNewInstance":"Creating new instance","callingProviderCreate":"Calling node to create instance","providerCreateProgress":"Node creation progress {n}%","preparingCreate":"Preparing instance creation","dbPreprocessing":"Database preprocessing complete","providerCreateSuccess":"Provider instance created successfully","providerCreateFailed":"Provider instance creation failed (details recorded)","waitingSSHReady":"Waiting for SSH service to be ready","waitingSSHReadyFailed":"Waiting for SSH service failed (details recorded)","instanceUnknownStatus":"Unknown instance status after creation: {name}","instanceNotRunnable":"Instance is not runnable after creation (diagnostics recorded)","configuringPortMappings":"Configuring port mappings","verifyingMonitorStatus":"Verifying monitoring status","settingSSHPassword":"Setting SSH password","verifyingSSHPassword":"Verifying SSH password availability","configuringNetworkMonitor":"Configuring network monitoring","startingTrafficSync":"Starting traffic synchronization","skipSSHDetection":"No port mapping, skipping SSH detection","sshPortOpened":"Instance SSH port is now open","createCompleted":"Instance created successfully","createCompletedWithWarning":"Instance created, but SSH password setup failed","createPostProcessFailed":"Instance post-processing failed","taskFailed":"Task failed","taskFailedDetail":"Task failure details","preparingRedemptionCreate":"Preparing redemption code instance creation","configuringAgentMonitor":"Configuring agent monitoring","redemptionCreateCompleted":"Redemption instance creation complete","updatingInstanceInfo":"Updating instance info","resetCompleted":"Reset completed","deletingInstance":"Deleting instance","deletingInstanceRetry":"Deleting instance (attempt {n})","cleaningMonitorData":"Cleaning monitor data","cleaningDatabaseRecords":"Cleaning database records","restoringPortMappings":"Restoring port mappings","getPortMappingInfo":"Fetching port mapping info","getInstancePrivateIP":"Fetching instance private IP","configuringPortMapping":"Configuring port mapping","startingPortForward":"Starting port forwarding","configuringRemotePortMapping":"Configuring port mapping on remote server","applyingRemotePortMapping":"Applying port mapping to remote server","updatingPortStatus":"Updating port status","deletingPortMappingInfo":"Deleting port mapping record","syncProviderPortMappings":"Syncing port mappings for node {name}","repairingPortMappings":"Rebuilding port forwarding from database records","generatingReport":"Sync complete, generating report"},"statuses":{"running":"Running","stopped":"Stopped","creating":"Creating","starting":"Starting","stopping":"Stopping","restarting":"Restarting","pending":"Pending","processing":"Processing","success":"Succeeded","succeeded":"Succeeded","failed":"Failed","error":"Error","cancelled":"Cancelled","cancelling":"Cancelling","active":"Active","inactive":"Inactive","healthy":"Healthy","unhealthy":"Unhealthy","partial":"Partial","unknown":"Unknown","completed":"Completed","online":"Online","offline":"Offline","frozen":"Frozen","ready":"Ready","deleting":"Deleting","disabled":"Disabled","timeout":"Timed out","unavailable":"Unavailable"},"taskNames":{"create":"Create instance","start":"Start","stop":"Stop","restart":"Restart","delete":"Delete instance","reset":"Reinstall","reset_password":"Reset password","create_snapshot":"Create snapshot","restore_snapshot":"Restore snapshot","delete_snapshot":"Delete snapshot","task":"Task","create_instance":"Create Instance","rebuild":"Rebuild Instance","create_port_mapping":"Create Port Mapping","delete_port_mapping":"Delete Port Mapping","sync_port_mappings":"Sync Port Mappings","repair_port_mappings":"Rebuild Port Forwarding","create_redemption_instance":"Redeem Code Instance","snapshot_create":"Create Snapshot","snapshot_delete":"Delete Snapshot","snapshot_restore":"Load Snapshot","monitor_sync":"Sync Monitoring Data","agent_deploy":"Deploy Monitoring Agent","agent_uninstall":"Uninstall Monitoring Agent","traffic_monitor_enable":"Enable Traffic Monitor","traffic_monitor_disable":"Disable Traffic Monitor","traffic_monitor_detect":"Detect Traffic Monitor","provider_image_cleanup":"Clean Node Images","provider_instance_sync":"Sync Node Instances","provider_orphan_cleanup":"Clean Orphan Instances","provider_health_check":"Provider Health Check","provider_i_o_limit_sync":"Sync Instance IO Limits","provider_runtime_reload":"Reload Provider Runtime","provider_recovery_sync":"Force Recovery Sync","provider_delete":"Delete Provider"},"networks":{"nat_ipv4":"Shared IPv4 (NAT)","nat_ipv4_ipv6":"Shared IPv4 + IPv6","dedicated_ipv4":"Dedicated IPv4","dedicated_ipv4_ipv6":"Dedicated IPv4 + IPv6","ipv6_only":"IPv6 only","no_port_mapping":"No port mapping"},"errors":{"SSH_MAPPING_MISSING":"Check that this instance has one active TCP SSH mapping.","SSH_ADDRESS_MISSING":"No SSH address is available.","REMOTE_CREDENTIAL_STORE_FAILED":"Unlock secure credential storage or use an SSH agent.","REMOTE_TARGET_CHANGED":"Verify the existing SSH target before retrying.","REMOTE_AUTH":"SSH authentication failed. Check the agent key or saved password.","REMOTE_NETWORK":"Check SSH connectivity and the mapped port.","REMOTE_TIMEOUT":"SSH timed out. Check the firewall and mapped port.","REMOTE_HOSTKEY":"Check the SSH host fingerprint with the instance console before retrying.","REMOTE_NOT_A_DIRECTORY":"Choose an existing, accessible directory.","REMOTE_WORKSPACE_FAILED":"Check SSH and directory permissions in DSH Remote.","REMOTE_SFTP":"Check SFTP permissions.","EXEC_REGISTER_FAILED":"Check the OpenSSH provider and existing registrations.","SSH_USERNAME_MISSING":"Configure a guest SSH user before connecting.","SSH_PASSWORD_MISSING":"No SSH password was returned. Use an SSH agent.","REMOTE_CREDENTIALS_INSECURE":"Check secure storage for the existing DSH Remote connection.","SSH_TARGET_INVALID":"Check the SSH address and username.","SSH_PORT_INVALID":"Check the SSH port.","REMOTE_BUSY":"This instance is already connecting.","EXEC_UNAVAILABLE":"Enable the Execution Host bundle in DSH and reopen this panel.","NATIVE_WORKSPACE_FAILED":"Check SSH connectivity, keys, the remote directory and the DSH runtime on the instance.","EXEC_BOOTSTRAP_FAILED":"Check Node.js, free disk space and network access on the instance.","REMOTE_UNAVAILABLE":"Enable the requested remote workspace extension in DSH.","FORBIDDEN":"This account or API token lacks the required permissions. For an older DSH device token, sign in again to renew its scopes.","CONNECTION_FAILED":"The controller did not respond. Check Tasks before retrying a change.","INSTANCE_NOT_RUNNING":"Start or unlock the instance before connecting."},"durationDays":"{n}d","durationHours":"{n}h","durationMinutes":"{n}m","durationSeconds":"{n}s","remaining":"{n}s remaining","dismiss":"Dismiss","usePassword":"Save instance password in the OS secure credential store","remoteMirrorReady":"SSH directory verified. Workspace registration is unconfirmed. Open the directory from DSH Remote.","addExec":"Register execution host","removeExec":"Disconnect execution host","execHint":"Register this instance for the current login with the native DSH OpenSSH provider. It uses your SSH key or agent. Select the host in DSH, verify its fingerprint and allow DSH to prepare its remote runtime before running tools.","removeExecHint":"Disconnect this execution host. Running tools may be interrupted. The instance will remain intact.","execRegistered":"Registered. Select the host in DSH to connect and verify its fingerprint.","execRegisteredChat":"Registered. Select the host in DSH, verify its fingerprint and wait for the connection before running tools. The current chat is unchanged.","execRemoved":"Execution host disconnected.","ports":"Port mappings","protocol":"Protocol","mapping":"Host → guest","snapshots":"Snapshots","openPanel":"Open in OneClickVirt","viewInstance":"View instance","cancelTask":"Cancel task","cancelRequested":"Cancellation requested. Check the final task status.","chooseNode":"Select an available node and supported instance type on this page.","noImages":"This node has no matching images for the selected type.","searchImage":"Filter images","retryCatalog":"Reload images and specifications","latestMetrics":"Showing the latest 24 samples.","tools":{"list_instances":"Instance list","get_instance_detail":"Instance details","list_ports":"Port mappings","list_snapshots":"Snapshots","get_task_detail":"Task progress","cancel_task":"Cancel task","start_instance":"Start instance","stop_instance":"Stop instance","restart_instance":"Restart instance","delete_instance":"Delete instance","create_instance":"Create instance","list_providers":"Nodes","health_check":"Check node health","get_metrics":"Resource monitoring","get_system_status":"Overview","resource":"Platform information","catalog":"Node catalog","tasks":"Tasks","instance_alias":"Display alias","list_images":"Images","get_instance_logs":"Instance diagnostics","register_exec_host":"Register execution host","unregister_exec_host":"Disconnect execution host","prepare_remote_workspace":"Prepare remote workspace","guide":"Usage guide","create_snapshot":"Create snapshot"},"openPlugin":"Open OneClickVirt","imageMinimumCpu":"Minimum CPU requirement is {cpu} cores.","unlimited":"Unlimited","noSpecs":"No options for {specs}. Check the remaining quota in Overview or try another node.","noNodes":"No eligible nodes on this page. Check node status, available slots and account permissions.","noMatchingImage":"No images match this filter.","snapshotName":"Snapshot name","snapshotHint":"A snapshot uses storage and a snapshot slot. Check Tasks for completion.","consoleOther":"Open OneClickVirt to use these connections","unavailableSSH":"Remote access requires a running, unlocked instance with an SSH user.","remoteSetup":"Remote connection setup","noMetrics":"No samples yet. Check that monitoring is enabled on the node.","refreshDetail":"Refresh details","noConsole":"No web viewer is available. Check other connections in OneClickVirt.","nativeWorkspace":"Create native DSH workspace","enableExec":"Enable Execution Host in DSH","nativeHint":"DSH connects using local SSH keys or the SSH agent. It can install its runtime on the instance. Open the workspace in a new chat to work there. After restarting DSH, register the same host again.","verifyHost":"Verify the SSH host key","verifyHint":"Compare the fingerprint with the instance console using ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub for ED25519. Only trust a match. This request expires in two minutes.","trustAction":"Fingerprint verified, connect","sandboxFull":"The remote host supports restricted commands. The current DSH session policy still applies.","sandboxLimited":"Restricted command support is unavailable or unverified. Check Bubblewrap and user namespaces on Linux. Restrictions will not be relaxed automatically.","filterNodes":"Filter this page by node, region, type or architecture","toolUnavailable":"No readable result. Open the panel to check the current state.","toolsMore":"Open the panel to see the remaining results.","applyMinimum":"Use image minimums","missingMinimums":"The image has no minimum memory or disk setting. Choose another image or contact the administrator.","noMinimum":"No available specification meets the image requirements. Check the remaining quota or choose another node.","memorySpec":"Memory specification","diskSpec":"Disk specification","networkDefault":"Platform default","verifiedSSH":"SSH directory verified","mayCancel":"Cancellable"},"zh":{"meta":{"title":"OneClickVirt","description":"在 DeepSeek Harness 中创建和管理虚拟机、容器与节点。"},"panel":"OneClickVirt","subtitle":"在 DSH 中管理虚拟机与容器","overview":"概览","instances":"实例","create":"创建实例","providers":"节点","tasks":"任务","settings":"插件设置","notConnected":"未登录","login":"登录","logout":"退出登录","address":"平台地址","loginMode":"登录方式","passwordLogin":"账号密码","tokenLogin":"API Token","username":"用户名","password":"密码","apiToken":"API Token","captcha":"加载／刷新验证码","captchaCode":"验证码（按需填写）","remember":"保持登录","rememberHint":"账号密码登录时，为本设备创建独立的长期 API Token，退出时撤销；已有 Token 沿用其有效期，退出不撤销。密码不保存。达到账号 Token 数量限制时，可使用已有 Token 或关闭保持登录。","allowHTTP":"允许此平台使用明文 HTTP（凭据将以明文传输）","revokeWarning":"已清除本地登录，但设备 Token 撤销失败，请到平台“个人中心 → API Token”删除对应的 DSH Token。","retryLogin":"暂时无法验证已保存的登录，请检查连接后重试。","retry":"重试连接","loading":"正在读取…","working":"处理中…","previous":"上一页","next":"下一页","empty":"暂无数据","saved":"已保存","submitted":"已提交，请查看任务和实例状态确认是否完成。","selectImage":"请从当前节点的镜像列表选择镜像。","name":"名称","cpu":"CPU 核心数","memory":"内存（MB）","disk":"硬盘（GB）","bandwidth":"带宽（Mbps）","user_id":"所属用户 ID（可选）","description":"说明","search":"搜索实例原名","originalName":"实例原名","status":"状态","refresh":"刷新","rawData":"原始排障数据","openConsole":"打开控制台","consoleUnavailable":"此实例当前没有可用的浏览器控制台。","consoleTicketHint":"内嵌控制台使用短期、仅限当前实例的访问票据。票据只保留在面板内，不会发送到对话。","unknown":"未知","yes":"是","no":"否","fields":{"id":"编号","name":"名称","alias":"显示别名","status":"状态","healthy":"健康","cpu":"CPU 核心数","memory":"内存（MB）","disk":"磁盘（MB）","cpuUsage":"CPU 使用率","memoryUsage":"内存使用率","ipAddress":"IP 地址","publicIP":"公网 IP","providerName":"节点","providerType":"节点类型","architecture":"架构","osType":"操作系统","osVersion":"系统版本","total":"总数","running":"运行中","stopped":"已停止","progress":"进度","statusMessage":"任务消息","errorMessage":"错误","taskType":"任务类型","type":"类型","createdAt":"创建时间","updatedAt":"更新时间","message":"消息","available":"可用","reason":"原因","statistics":"统计","totalUsers":"用户总数","totalProviders":"节点总数","totalVMs":"虚拟机数量","totalContainers":"容器数量","activeUsers":"活跃用户","totalInstances":"实例总数","runningInstances":"运行中实例","activeProviders":"活跃节点","totalCpuCores":"CPU 总数","usedCpuCores":"已用 CPU","totalMemoryMB":"内存总量（MB）","usedMemoryMB":"已用内存（MB）","totalDiskMB":"磁盘总量（MB）","usedDiskMB":"已用磁盘（MB）","systemStatus":"主控状态","uptime":"运行时间","diskUsage":"磁盘使用率","instances":"实例","containers":"容器","vms":"虚拟机","recentInstances":"最近实例","recentUsers":"最近用户","user":"用户","usedQuota":"已用配额","totalQuota":"配额总量","currentInstances":"当前实例数","maxInstances":"实例上限","maxCpu":"CPU 上限","maxMemory":"内存上限（MB）","maxDisk":"磁盘上限（MB）","maxSnapshots":"快照槽位","usedSnapshots":"已用快照","remainingSnapshots":"剩余快照","providerId":"节点编号","instanceId":"实例编号","userId":"用户编号","image":"镜像","networkType":"网络类型","ipv6Address":"IPv6 地址","publicIPv6":"公网 IPv6","privateIP":"内网 IP","sshPort":"SSH 端口","username":"用户名","region":"地区","country":"国家","city":"城市","healthStatus":"健康状态","agentRuntimeStatus":"Agent 状态","runningTasksCount":"运行中任务","allocatedCpuCores":"已分配 CPU","allocatedMemory":"已分配内存（MB）","allocatedDisk":"已分配磁盘（MB）","usedTraffic":"已用流量（MB）","error":"错误","frozenReason":"冻结原因","overview":"概览","resourceUsage":"资源使用","quota":"配额","instanceName":"实例","instanceType":"实例类型","userName":"所属用户","bandwidth":"带宽（Mbps）","startedAt":"开始时间","completedAt":"完成时间","expiresAt":"到期时间","queuePosition":"前方任务数","estimatedWaitTime":"预计等待（秒）","remainingTime":"剩余时间（秒）","cancelReason":"取消原因","hasSshMapping":"SSH 映射","description":"说明","allowedNetworkTypes":"额外可选网络","container_enabled":"可开容器","vm_enabled":"可开虚拟机","containerEnabled":"可开容器","vmEnabled":"可开虚拟机","availableContainerSlots":"可用容器名额","availableVMSlots":"可用虚拟机名额","instanceCount":"实例数","nodeCpuCores":"节点 CPU 核心数","maxSnapshotsPerInstance":"单实例快照上限","trafficOperationLockMessage":"流量限制","nodeMemoryTotal":"节点内存（MB）","nodeDiskTotal":"节点磁盘（MB）","currentContainerCount":"当前容器数","currentVMCount":"当前虚拟机数","availableCpuCores":"剩余 CPU 核心数","availableMemory":"可用内存（MB）","availableDisk":"可用磁盘（MB）","taskId":"任务编号","hostPort":"宿主端口","guestPort":"实例端口","protocol":"协议","title":"标题","remotePath":"远程目录","workspaceRegistered":"工作区已登记","sizeBytes":"大小（字节）","minMemoryMB":"最低内存（MB）","minDiskMB":"最低磁盘（MB）","minCpu":"最低 CPU","enforcement":"命令隔离能力","registered":"主机已注册","displayName":"显示名称","bootWarning":"启动兼容性"},"resources":"配置","actions":"操作","start":"开机","stop":"关机","restart":"重启","alias":"备注别名","delete":"删除","provider":"节点","instanceType":"实例类型","container":"容器","vm":"虚拟机","cgroupV1Note":"此归档的旧版 systemd 在纯 cgroup v2 宿主机上无法启动。请选用支持 cgroup v1 的节点，或改用较新的镜像。","idroidDisplayTag":"未显示画面","idroidDisplayNote":"此标签在 ARM64 启动测试中未显示画面，建议选择 iDroid v0.8 或更高版本。","cgroupV1Tag":"需 cgroup v1","imageImport":"导入","imageInit":"初始化","imageBoot":"启动","imageTimeouts":"镜像等待上限（秒）","imageMinimumMemory":"最低内存：{memory} MB。","imageMinimumDisk":"最低磁盘：{disk} MB。","resourceMinimumMismatch":"当前规格未满足该镜像的最低要求。","image":"镜像","network":"网络类型","createHint":"镜像和规格 ID 从所选节点读取，配额、可用性与权限仍由 OneClickVirt 校验。","defaultNetwork":"网络类型留空时沿用平台默认设置。","health":"健康检查","metrics":"资源监控","task":"任务","progress":"进度","details":"详情","sidebar":"在左侧栏显示 OneClickVirt","sidebarHint":"隐藏后可从左侧栏“更多”重新打开。","persistent":"登录已保存在 DSH 主机","temporary":"仅本次登录","hostHint":"凭据保存在 DSH 主机的凭据服务或插件私有文件中；浏览器只保存界面偏好和创建选项。卸载前请先退出登录以清除记录。","headless":"CLI／CI 可使用同一套原生工具。在运行 DSH 的主机上配置下列环境变量，请勿把凭据发到对话中。","version":"插件版本","close":"关闭","cancel":"取消","confirm":"确认操作","aliasHint":"最多 128 个字符，留空恢复原名显示；搜索与宿主机标识仍使用原名。","deleteHint":"此操作将永久删除实例。请输入完整实例原名确认。","diagnostics":"诊断","logsHint":"当前 API 可读取实例状态与任务错误，暂不提供客户机内部日志。","restore":"打开 OneClickVirt","installerStarted":"安装环境已启动，请打开控制台完成安装或首次设置。","viewerReady":"网页控制台和客体画面已就绪。","taskHint":"页面显示时每 10 秒刷新状态；任务受理后仍可能失败，请确认最终状态。","standaloneTitle":"OneClickVirt 主控安装","standaloneHint":"此插件只连接到独立安装的 OneClickVirt 主控。请先安装并运行主控，之后才能登录、关联插件和管理资源。","about":"关于本项目","aboutProject":"OneClickVirt","aboutDescription":"此 DSH 插件连接到独立安装的 OneClickVirt 主控。主控完成安装并运行后，才能登录、关联和执行管理操作。","installation":"安装说明","basicInstallation":"基础安装","advancedInstallation":"高级安装","repositories":"项目仓库","githubRepository":"GitHub 仓库","cnbRepository":"CNB 镜像仓库","pluginUpdateAvailable":"OneClickVirt 插件有新版本","pluginUpdateVersions":"当前版本 {current}，最新版本 {latest}。","openPluginManager":"在 DSH 插件管理器查看更新","pluginUpdateCheckFailed":"暂时无法检查 OneClickVirt 插件更新。","checkPluginUpdateAgain":"重新检查","remoteSandbox":"准备 DSH Remote 工作区","remoteUnavailable":"DSH Remote 不可用","remoteUnavailableHint":"请在 DSH 插件管理器中启用“主机”（Execution Host），再刷新实例详情。也可以使用可选的 dsh-remote 创建 SSH 镜像工作区。","remotePath":"远程目录","remotePathHint":"填写 SSH 用户可访问的现有目录绝对路径。","remoteWorkspaceWarning":"DSH Remote 将创建备用连接、本地镜像并在 ~/.ssh/config 写入主机配置。默认使用 SSH Agent。勾选后只为已信任的主机将密码保存到系统安全凭据存储。当前主机和对话保持不变。","createRemoteWorkspace":"创建远程工作区","remoteWorkspaceReady":"工作区已登记。请从 DSH 工作区列表打开并新建对话，当前对话没有切换。","steps":{"installerStarted":"安装环境已启动，请打开控制台完成安装或首次设置。","viewerReady":"网页控制台和客体画面已就绪。","preparing":"准备实例","downloadingImage":"下载镜像","creatingInstance":"创建实例","startingInstance":"启动实例","configuringNetwork":"配置网络","completed":"已完成","parseTaskData":"正在解析任务数据","getInstanceInfo":"正在获取实例信息","getProviderConfig":"正在获取节点配置","getProviderInfo":"正在获取节点信息","connectProvider":"正在连接节点服务","verifyingStart":"实例启动成功，正在验证状态","updatingInstanceStatus":"正在更新实例状态","initMonitoring":"正在初始化监控服务","initTrafficMonitor":"正在初始化流量监控","syncTrafficData":"正在同步流量数据","finalSyncTrafficData":"正在同步最新流量数据","stoppingInstance":"正在停止实例","verifyingStop":"实例停止成功，正在验证状态","restartingInstance":"正在重启实例","verifyingRestart":"实例重启成功，正在验证状态","reinitMonitoring":"正在重新初始化监控服务","reinitTrafficMonitor":"正在重新初始化流量监控","reinitMonitoringService":"正在重新初始化监控","verifyingInstanceStatus":"正在验证实例状态","generatingPassword":"正在生成新密码","settingPassword":"正在设置新密码","settingPasswordRetry":"正在设置新密码（第{n}次尝试）","updatingDatabase":"正在更新数据库记录","preparingReset":"正在准备重置","deletingOldInstance":"正在删除旧实例","cleaningOldData":"正在清理旧实例数据","creatingNewInstance":"正在创建新实例","callingProviderCreate":"正在调用节点创建实例","providerCreateProgress":"节点创建进度 {n}%","preparingCreate":"正在准备实例创建","dbPreprocessing":"数据库预处理完成","providerCreateSuccess":"Provider创建实例成功","providerCreateFailed":"Provider创建实例失败（已记录详情）","waitingSSHReady":"等待实例SSH服务就绪","waitingSSHReadyFailed":"等待实例SSH服务失败（已记录详情）","instanceUnknownStatus":"实例创建后状态未知：{name}","instanceNotRunnable":"实例创建后未处于可运行状态（已记录诊断）","configuringPortMappings":"正在配置端口映射","verifyingMonitorStatus":"正在验证监控状态","settingSSHPassword":"正在设置SSH密码","verifyingSSHPassword":"正在验证SSH密码可用性","configuringNetworkMonitor":"正在配置网络监控","startingTrafficSync":"正在启动流量同步","skipSSHDetection":"无端口映射模式，跳过SSH检测","sshPortOpened":"实例SSH端口已开放","createCompleted":"实例创建成功","createCompletedWithWarning":"实例创建成功，但SSH密码设置失败","createPostProcessFailed":"实例创建后处理失败","taskFailed":"任务失败","taskFailedDetail":"任务失败详情","preparingRedemptionCreate":"正在准备兑换码实例创建","configuringAgentMonitor":"正在配置Agent监控","redemptionCreateCompleted":"兑换码实例创建完成","updatingInstanceInfo":"正在更新实例信息","resetCompleted":"重置完成","deletingInstance":"正在删除实例","deletingInstanceRetry":"正在删除实例（第{n}次尝试）","cleaningMonitorData":"正在清理监控数据","cleaningDatabaseRecords":"正在清理数据库记录","restoringPortMappings":"正在恢复端口映射","getPortMappingInfo":"正在获取端口映射信息","getInstancePrivateIP":"正在获取实例内网IP地址","configuringPortMapping":"正在配置端口映射","startingPortForward":"正在启动端口转发","configuringRemotePortMapping":"正在远程服务器上配置端口映射","applyingRemotePortMapping":"正在应用端口映射到远程服务器","updatingPortStatus":"正在更新端口状态","deletingPortMappingInfo":"正在删除端口映射记录","syncProviderPortMappings":"正在同步节点 {name} 的端口映射","repairingPortMappings":"正在按数据库记录重建端口转发","generatingReport":"同步完成，正在生成报告"},"statuses":{"running":"运行中","stopped":"已停止","creating":"创建中","starting":"启动中","stopping":"停止中","restarting":"重启中","pending":"等待中","processing":"处理中","success":"成功","succeeded":"成功","failed":"失败","error":"错误","cancelled":"已取消","cancelling":"取消中","active":"活跃","inactive":"未启用","healthy":"健康","unhealthy":"异常","partial":"部分可用","unknown":"未知","completed":"已完成","online":"在线","offline":"离线","frozen":"已冻结","ready":"就绪","deleting":"删除中","disabled":"已停用","timeout":"超时","unavailable":"不可用"},"taskNames":{"create":"创建实例","start":"启动","stop":"停止","restart":"重启","delete":"删除实例","reset":"重装系统","reset_password":"重置密码","create_snapshot":"创建快照","restore_snapshot":"恢复快照","delete_snapshot":"删除快照","task":"任务","create_instance":"创建实例","rebuild":"重建实例","create_port_mapping":"创建端口映射","delete_port_mapping":"删除端口映射","sync_port_mappings":"同步端口映射","repair_port_mappings":"重建端口转发","create_redemption_instance":"兑换开设实例","snapshot_create":"创建快照","snapshot_delete":"删除快照","snapshot_restore":"加载快照","monitor_sync":"同步监控数据","agent_deploy":"部署监控 Agent","agent_uninstall":"卸载监控 Agent","traffic_monitor_enable":"启用流量监控","traffic_monitor_disable":"禁用流量监控","traffic_monitor_detect":"检测流量监控","provider_image_cleanup":"清理节点镜像","provider_instance_sync":"同步节点实例","provider_orphan_cleanup":"清理孤儿实例","provider_health_check":"节点健康检查","provider_i_o_limit_sync":"同步实例IO限速","provider_runtime_reload":"刷新节点运行时连接","provider_recovery_sync":"强制恢复同步","provider_delete":"删除节点"},"networks":{"nat_ipv4":"共享 IPv4（NAT）","nat_ipv4_ipv6":"共享 IPv4 + IPv6","dedicated_ipv4":"独立 IPv4","dedicated_ipv4_ipv6":"独立 IPv4 + IPv6","ipv6_only":"仅 IPv6","no_port_mapping":"无端口映射"},"errors":{"SSH_MAPPING_MISSING":"请检查实例是否有唯一可用的 TCP SSH 映射。","SSH_ADDRESS_MISSING":"该实例没有可用的 SSH 地址。","REMOTE_CREDENTIAL_STORE_FAILED":"请解锁系统凭据存储或使用 SSH Agent。","REMOTE_TARGET_CHANGED":"已有连接与当前实例不匹配，请先核对 SSH 地址、端口和用户。","REMOTE_AUTH":"SSH 验证失败，请检查密钥或已保存的密码。","REMOTE_NETWORK":"请检查 SSH 连通性与映射端口。","REMOTE_TIMEOUT":"SSH 连接超时，请检查防火墙和映射端口。","REMOTE_HOSTKEY":"请通过实例控制台核实 SSH 主机指纹后再重试。","REMOTE_NOT_A_DIRECTORY":"请选择 SSH 用户有权访问的现有目录。","REMOTE_WORKSPACE_FAILED":"请在 DSH Remote 中检查 SSH 连接和目录权限。","REMOTE_SFTP":"请检查 SFTP 和目录访问权限。","EXEC_REGISTER_FAILED":"请检查 DSH 的 OpenSSH 提供方和已有执行主机。","SSH_USERNAME_MISSING":"请先为实例配置可登录的 SSH 用户。","SSH_PASSWORD_MISSING":"主控未提供此实例的 SSH 密码，请使用 SSH Agent。","REMOTE_CREDENTIALS_INSECURE":"现有 DSH Remote 连接未使用安全凭据存储，请先检查。","SSH_TARGET_INVALID":"请检查 SSH 地址和用户名。","SSH_PORT_INVALID":"请检查 SSH 端口。","REMOTE_BUSY":"正在为该实例准备连接。","EXEC_UNAVAILABLE":"请在 DSH 启用执行主机扩展并重新打开面板。","NATIVE_WORKSPACE_FAILED":"请检查 SSH 连通性、密钥、远端目录和实例内的 DSH 运行环境。","EXEC_BOOTSTRAP_FAILED":"请检查实例内的 Node.js 版本、剩余磁盘和网络。","REMOTE_UNAVAILABLE":"请在 DSH 中启用对应的远程工作区扩展。","FORBIDDEN":"当前账号或 API Token 缺少操作权限。旧版 DSH 设备令牌可通过重新登录更新权限。","CONNECTION_FAILED":"主控没有响应。重试操作前请先检查任务。","INSTANCE_NOT_RUNNING":"请先启动或解锁实例。"},"durationDays":"{n} 天","durationHours":"{n} 小时","durationMinutes":"{n} 分","durationSeconds":"{n} 秒","remaining":"剩余 {n} 秒","dismiss":"知道了","usePassword":"用系统安全凭据存储保存实例密码","remoteMirrorReady":"SSH 目录验证通过，暂未确认工作区登记。请在 DSH Remote 中打开该目录。","addExec":"注册执行主机","removeExec":"断开执行主机","execHint":"使用 DSH 原生 OpenSSH 提供方为本次登录注册实例，使用本机 SSH 密钥或 Agent。请在 DSH 中选择执行主机、核对指纹，并允许 DSH 准备远端运行环境后再使用工具。","removeExecHint":"即将断开这台执行主机，正在执行的工具可能中断，实例将保留。","execRegistered":"已注册，请在 DSH 中选择执行主机并核对 SSH 指纹后连接。","execRegisteredChat":"执行主机已注册。请在 DSH 中选择主机并核对 SSH 指纹，连接后再运行工具。当前对话未切换。","execRemoved":"执行主机已断开。","ports":"端口映射","protocol":"协议","mapping":"宿主端口 → 实例端口","snapshots":"快照","openPanel":"在主控中查看","viewInstance":"查看实例","cancelTask":"取消任务","cancelRequested":"已申请取消，请确认任务最终状态。","chooseNode":"请在当前页选择可用节点和支持的实例类型。","noImages":"当前节点没有适配该实例类型的镜像。","searchImage":"筛选镜像","retryCatalog":"重新加载镜像和规格","latestMetrics":"显示最近 24 条采样。","tools":{"list_instances":"实例列表","get_instance_detail":"实例详情","list_ports":"端口映射","list_snapshots":"实例快照","get_task_detail":"任务进度","cancel_task":"取消任务","start_instance":"开机","stop_instance":"关机","restart_instance":"重启实例","delete_instance":"删除实例","create_instance":"创建实例","list_providers":"节点列表","health_check":"节点健康检查","get_metrics":"资源监控","get_system_status":"平台概览","resource":"平台信息","catalog":"节点镜像和规格","tasks":"任务列表","instance_alias":"修改备注别名","list_images":"镜像列表","get_instance_logs":"实例诊断","register_exec_host":"注册执行主机","unregister_exec_host":"断开执行主机","prepare_remote_workspace":"准备远程工作区","guide":"使用指南","create_snapshot":"创建快照"},"openPlugin":"打开 OneClickVirt","imageMinimumCpu":"至少需要 {cpu} 个 CPU 核心。","unlimited":"不限","noSpecs":"以下配置暂无可选项，{specs}。请在概览中核对剩余配额，或切换节点后重试。","noNodes":"当前页没有可创建实例的节点。请核对节点状态、剩余名额和账号权限。","noMatchingImage":"没有匹配的镜像。请修改筛选条件。","snapshotName":"快照名称","snapshotHint":"创建快照会占用快照名额和存储空间，完成情况可在任务中查看。","consoleOther":"请在主控中使用以下连接方式","unavailableSSH":"远程连接需要正在运行且未锁定的实例，并已配置 SSH 用户。","remoteSetup":"查看远程连接设置","noMetrics":"暂无监控采样。请检查节点监控是否启用。","refreshDetail":"刷新详情","noConsole":"暂无可用的网页控制台，请在主控查看其他连接方式。","nativeWorkspace":"创建 DSH 原生工作区","enableExec":"在 DSH 中启用“主机”","nativeHint":"DSH 使用本机 SSH 密钥或 SSH Agent 连接，可能在实例内安装运行环境。请在该工作区中新建对话，重启 DSH 后需要重新注册执行主机。","verifyHost":"核对 SSH 主机指纹","verifyHint":"请通过实例控制台独立核对指纹。对于 ED25519，可运行 ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub。只有完全一致时才可信任，本次确认两分钟内有效。","trustAction":"指纹已核对，继续连接","sandboxFull":"远端支持命令隔离，实际权限由 DSH 会话策略决定。","sandboxLimited":"远端命令隔离不可用或尚未确认。Linux 上请检查 Bubblewrap 和用户命名空间。不会自动放宽隔离。","filterNodes":"筛选本页节点、地区、类型或架构","toolUnavailable":"没有可读结果，请打开面板核对最新状态。","toolsMore":"更多结果请在面板查看。","applyMinimum":"按镜像最低要求补齐配置","missingMinimums":"镜像缺少最低内存或磁盘配置。请选择其他镜像，或联系管理员补全配置。","noMinimum":"当前可选规格无法满足镜像要求，请检查剩余配额或更换节点。","memorySpec":"内存规格","diskSpec":"硬盘规格","networkDefault":"平台默认","verifiedSSH":"SSH 目录验证通过","mayCancel":"可取消"}}
    const preferenceKey = 'oneclickvirt.dsh.ui.v1', saved = { tab: 'overview', sidebar: true, address: '', drafts: {} }
    try { const value = JSON.parse(localStorage.getItem(preferenceKey) || '{}'); for (const key of Object.keys(saved)) if (typeof value[key] === typeof saved[key]) saved[key] = value[key] } catch {}
    const persist = () => { try { localStorage.setItem(preferenceKey, JSON.stringify(saved)) } catch {} }
    let updateSidebar = () => {}, disposed = false, seat = null, pendingInstance = null
    const observers = new Set(), notifySeat = value => { seat = value; for (const fn of observers) fn() }
    const subscribeSeat = fn => { observers.add(fn); return () => observers.delete(fn) }
    async function api(input, signal) {
      const response = await fetch('/api/oneclickvirt.plugin', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(input), signal })
      const result = await response.json()
      // A native bridge can finish reading the body after the page was disposed.
      signal?.throwIfAborted()
      if (!response.ok) { const error = new Error(result.error?.message || 'OneClickVirt request failed'); error.code = result.error?.code; throw error }
      return result.data
    }
    const rows = data => Array.isArray(data) ? data : Array.isArray(data?.list) ? data.list : []
    const supportedTypes = (node, admin) => {
      if (!node || node.isFrozen || ['inactive', 'offline', 'disabled'].includes(node.status) || (!admin && node.redeemCodeOnly)) return []
      return ['container', 'vm'].filter(type => {
        const enabled = node[type + 'Enabled'] ?? node[type + '_enabled']
        const slots = node[type === 'vm' ? 'availableVMSlots' : 'availableContainerSlots']
        const permitted = node[type === 'vm' ? 'canCreateVM' : 'canCreateContainer']
        return enabled !== false && enabled !== 0 && (admin || permitted !== false && (slots == null || Number(slots) === -1 || Number(slots) > 0))
      })
    }
    const original = row => row.name || row.instanceName || String(row.id)
    const display = row => row.alias || original(row)
    const imageResourceRequirements = (image, draft, configuration, admin) => {
      const minimumCpu = Number(image?.minCpu) || 0
      const cpuSpec = (configuration?.cpuSpecs || []).find(row => String(row.id) === String(draft.cpu_id))
      const cpu = Number(admin ? draft.cpu : cpuSpec?.cores)
      const minimumMemoryMB = Number(image?.minMemoryMB) || 0, minimumDiskMB = Number(image?.minDiskMB) || 0
      const memorySpec = (configuration?.memorySpecs || []).find(row => String(row.id) === String(draft.memory_id))
      const diskSpec = (configuration?.diskSpecs || []).find(row => String(row.id) === String(draft.disk_id))
      const memoryMB = admin ? Number(draft.memory) : Number(memorySpec?.sizeMB)
      const diskMB = admin ? Number(draft.disk) * 1024 : Number(diskSpec?.sizeMB)
      return {
        minimumCpu, minimumMemoryMB, minimumDiskMB,
        ready: (!minimumCpu || cpu >= minimumCpu) && (!minimumMemoryMB || memoryMB >= minimumMemoryMB) && (!minimumDiskMB || diskMB >= minimumDiskMB),
      }
    }
    const field = (label, value, set, options = {}) => h('label', { key: options.name || label }, label, h('input', { 'aria-label': label, value: value ?? '', onChange: e => set(e.target.value), ...options }))
    const select = (label, value, set, items, disabled = false) => h('label', { key: label }, label, h('select', { 'aria-label': label, value: value ?? '', onChange: e => set(e.target.value), disabled }, h('option', { value: '' }, '—'), ...items.map(([id, text]) => h('option', { key: id, value: id }, text))))
    function Icon() { return h('svg', { width: 20, height: 20, viewBox: '0 0 24 24', fill: 'none', stroke: 'currentColor', strokeWidth: 1.7, 'aria-hidden': true }, h('rect', { x: 3, y: 3, width: 18, height: 7, rx: 2 }), h('rect', { x: 3, y: 14, width: 18, height: 7, rx: 2 }), h('path', { d: 'M7 6.5h1m3 0h6M7 17.5h1m3 0h6' })) }
    function Seat() {
      const ref = React.useRef(null)
      React.useLayoutEffect(() => {
        const measure = () => { const rect = ref.current?.getBoundingClientRect(); if (rect) notifySeat({ top: rect.top, left: rect.left, width: rect.width, height: rect.height }) }
        const resize = new ResizeObserver(measure); resize.observe(ref.current); window.addEventListener('resize', measure); measure()
        return () => { resize.disconnect(); window.removeEventListener('resize', measure); notifySeat(null) }
      }, [])
      return h('div', { ref, style: { height: '100%', minHeight: 0 } })
    }
    function Keeper({ t, openUpdate, openExtension }) {
      const rect = React.useSyncExternalStore(subscribeSeat, () => seat), [started, start] = React.useState(Boolean(rect))
      React.useEffect(() => { if (rect) start(true) }, [Boolean(rect)])
      if (!started && !rect) return null
      return h('div', { 'data-oneclickvirt-keeper': true, hidden: !rect, style: { position: 'fixed', ...(rect || {}), display: rect ? 'block' : 'none', zIndex: 0, pointerEvents: rect ? 'auto' : 'none' } }, h(Panel, { t, visible: Boolean(rect), openUpdate, openExtension }))
    }
    const css = `.ocv{height:100%;overflow:auto;background:var(--dsw-alias-bg-base,#f6f8fc);color:var(--dsw-alias-label-primary,#18283d);font:14px/1.6 system-ui,sans-serif;box-sizing:border-box}
      .ocv *{box-sizing:border-box}
      .ocv-inner{max-width:1240px;margin:auto}
      .ocv header{display:flex;align-items:center;justify-content:space-between;gap:14px;margin-bottom:24px;flex-wrap:wrap}
      .ocv-brand{display:flex;align-items:center;gap:13px}
      .ocv-mark{background:#315cdb;color:white;border-radius:14px;padding:12px;display:grid;place-items:center}
      .ocv h1{font-size:25px;letter-spacing:-.5px;line-height:1.3;margin:0}
      .ocv h2{font-size:17px;margin:0 0 16px}
      .ocv small,.ocv-muted{color:var(--dsw-alias-label-secondary,#697b92)}
      .ocv nav{display:flex;gap:5px;overflow:auto;margin:0 0 24px;padding:4px;border:1px solid var(--dsw-alias-border-l2,#dee5ef);border-radius:12px;width:max-content;max-width:100%}
      .ocv button,.ocv input,.ocv select,.ocv textarea{font:inherit;color:inherit;background:var(--dsw-alias-bg-layer-1,#fff);border:1px solid var(--dsw-alias-border-l2,#dce4ef);border-radius:8px;padding:9px 12px;max-width:100%}
      .ocv button{cursor:pointer;line-height:1.4}
      .ocv button:hover{background:var(--dsw-alias-interactive-bg-hover,#edf2ff)}
      .ocv button:disabled{opacity:.45;cursor:default}
      .ocv .ocv-primary,.ocv nav [aria-selected=true]{background:#315cdb;color:white;border-color:#315cdb}
      .ocv .ocv-danger{color:#d23d51}
      .ocv :focus-visible{outline:2px solid #6488ef;outline-offset:3px}
      .ocv-card{padding:22px;border:1px solid var(--dsw-alias-border-l2,#e1e7f0);background:var(--dsw-alias-bg-layer-1,#fff);border-radius:15px;margin-bottom:18px;min-width:0}
      .ocv-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:18px}
      .ocv-stack{display:flex;flex-direction:column;gap:14px}
      .ocv-row{display:flex;align-items:center;gap:9px;flex-wrap:wrap}
      .ocv-between{justify-content:space-between}
      .ocv label{display:flex;flex-direction:column;gap:6px;font-size:13px}
      .ocv label input,.ocv label select{width:100%}
      .ocv .ocv-check{flex-direction:row;align-items:center;gap:9px}
      .ocv-check input{width:auto!important;accent-color:#315cdb}
      .ocv-actions{display:flex;gap:8px;flex-wrap:wrap;margin-top:18px}
      .ocv-help{font-size:12px;color:var(--dsw-alias-label-secondary,#697b92);margin:9px 0}
      .ocv-error,.ocv-toast{padding:12px 16px;border-radius:10px;margin-bottom:18px;white-space:pre-wrap;overflow-wrap:anywhere}
      .ocv-error{background:#e44e5f12;color:var(--dsw-alias-state-error-primary,#b82740)}
      .ocv-toast{background:#315cdb12;color:var(--dsw-alias-label-primary,#25499b)}
      .ocv-table{overflow:auto}
      .ocv table{width:100%;border-collapse:collapse;font-size:13px}
      .ocv th,.ocv td{text-align:left;padding:12px 10px;vertical-align:top;border-bottom:1px solid var(--dsw-alias-border-l2,#e8edf4)}
      .ocv td small{display:block;overflow-wrap:anywhere}
      .ocv pre{white-space:pre-wrap;overflow-wrap:anywhere;font:12px/1.7 ui-monospace,monospace;background:var(--dsw-alias-bg-base,#f7f9fc);padding:16px;border-radius:9px;max-height:480px;overflow:auto;margin:12px 0 0}
      .ocv-badge{font-size:12px;padding:4px 9px;border-radius:20px;background:#315cdb12;display:inline-block}
      .ocv-empty{padding:30px;text-align:center;color:var(--dsw-alias-label-secondary,#697b92)}
      .ocv-data-grid{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:10px;margin:14px 0}
      .ocv-overview-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:14px;margin:14px 0}
      .ocv-overview-card{min-width:0;padding:16px;border:1px solid var(--dsw-alias-border-l2,#e8edf4);border-radius:12px;background:var(--dsw-alias-bg-base,#f8faff)}
      .ocv-overview-card h3{font-size:14px;margin:0 0 8px}
      .ocv-data-item{min-width:0;padding:12px;border:1px solid var(--dsw-alias-border-l2,#e8edf4);border-radius:10px;background:var(--dsw-alias-bg-base,#f8faff)}
      .ocv-data-item dt{font-size:12px;color:var(--dsw-alias-label-secondary,#697b92);overflow-wrap:anywhere}
      .ocv-data-item dd{margin:5px 0 0;font-weight:600;overflow-wrap:anywhere}
      .ocv-raw{margin-top:14px}
      .ocv-raw summary{cursor:pointer;color:var(--dsw-alias-label-secondary,#697b92)}
      .ocv-modal-backdrop{position:fixed;inset:0;z-index:200;background:#0a173c66;display:grid;place-items:center;padding:20px}
      .ocv-modal{width:min(540px,100%);max-height:85vh;overflow:auto;background:var(--dsw-alias-bg-layer-1,#fff);border-radius:16px;padding:26px;box-shadow:0 20px 80px #0003}
      .ocv-console-modal{width:min(1200px,100%);height:min(800px,90vh);display:flex;flex-direction:column}
      .ocv-console-frame{width:100%;flex:1;min-height:300px;border:1px solid var(--dsw-alias-border-l2,#dce4ef);border-radius:10px;background:#111}
      .ocv a{color:#315cdb;overflow-wrap:anywhere}
      .ocv-captcha{max-height:70px;max-width:220px}
      .ocv-menu{border:0;background:none;color:inherit;padding:8px 12px;cursor:pointer;width:100%;text-align:left}
      .ocv{container-type:inline-size;padding:0;overscroll-behavior:contain;overflow-wrap:anywhere;isolation:isolate}
      .ocv-inner{padding:calc(22px + var(--dsh-frame-top-clearance,0px)) 24px 36px}
      .ocv :is(.ocv-row,.ocv-grid,.ocv-stack,.ocv-brand,.ocv-actions)>*{min-width:0;max-width:100%}
      .ocv .ocv-brand .ocv-mark{flex:none}
      .ocv h2{margin:0}
      .ocv h3{font-size:15px;margin:18px 0 10px}
      .ocv .ocv-between{margin-bottom:12px}
      .ocv [data-plugin-update],.ocv [data-plugin-update-error]{flex-direction:row;align-items:center;flex-wrap:wrap;gap:6px 12px;padding:9px 14px}
      .ocv [data-plugin-update] h2{font-size:13px}
      .ocv [data-plugin-update] p,.ocv [data-plugin-update-error] p{margin:0}
      .ocv [data-plugin-update] button,.ocv [data-plugin-update-error] button{margin-left:auto;font-size:12px;padding:5px 9px}
      .ocv button[aria-pressed=true]{border-color:#315cdb;background:#315cdb12}
      .ocv .ocv-overview-card:last-child:nth-child(odd){grid-column:1/-1}
      .ocv .ocv-toast{display:flex;justify-content:space-between;gap:10px;align-items:center}
      .ocv .ocv-toast button{padding:4px 8px;flex-shrink:0}
      .ocv nav{flex-wrap:wrap;width:fit-content;overflow:visible;margin-bottom:16px}
      .ocv nav button{padding:8px 12px;border-color:transparent;background:transparent}
      .ocv nav button[aria-selected=true]{background:#315cdb}
      .ocv button{white-space:normal;overflow-wrap:anywhere;min-height:32px}
      .ocv :is(input,select){min-width:0;line-height:1.4}
      .ocv select{text-overflow:ellipsis;white-space:nowrap}
      .ocv .ocv-search{align-items:flex-end;margin-bottom:12px}
      .ocv-search label{flex:1 1 140px}
      .ocv-search label:first-child{flex:2 1 220px}
      .ocv .ocv-table{overflow:visible}
      .ocv table{min-width:0;table-layout:fixed}
      .ocv td,.ocv th{vertical-align:middle;overflow-wrap:anywhere;line-height:1.5}
      .ocv td button{padding:5px 9px}
      .ocv td .ocv-row{gap:6px}
      .ocv .ocv-link{padding:0;background:none;color:var(--dsw-alias-label-link,#426be5);border:none;text-align:start;font-weight:600}
      .ocv .ocv-table[data-table=instances] th:nth-child(2){width:13%}
      .ocv .ocv-table[data-table=instances] th:last-child{width:40%}
      .ocv .ocv-table[data-table=providers] th:nth-child(2){width:15%}
      .ocv .ocv-table[data-table=providers] th:nth-child(3){width:17%}
      .ocv .ocv-table[data-table=providers] th:last-child{width:38%}
      .ocv .ocv-table[data-table=tasks] th:nth-child(2){width:14%}
      .ocv .ocv-table[data-table=tasks] th:nth-child(3){width:19%}
      .ocv .ocv-table[data-table=tasks] th:last-child{width:41%}
      .ocv .ocv-table[data-table=metrics] th:nth-child(2){width:15%}
      .ocv .ocv-table[data-table=ports] th:nth-child(2){width:46%}
      .ocv td .ocv-row button{flex:none;max-width:100%}
      .ocv .ocv-row .ocv-badge,.ocv .ocv-row>span{max-width:100%}
      .ocv .ocv-remote{border-block-end:1px solid var(--dsw-alias-border-l2,#dee5ef);padding:12px 0}
      .ocv .ocv-remote summary{cursor:pointer;font-weight:600}
      .ocv .ocv-remote[open] summary{margin-bottom:10px}
      .ocv .ocv-remote code,.ocv .ocv-modal code{display:block;overflow-wrap:anywhere;white-space:normal}
      .ocv .ocv-card form :is(input,select){min-height:40px}
      .ocv .ocv-card form button[type=submit]{align-self:flex-start}
      .ocv .ocv-card form.ocv-search button[type=submit]{align-self:flex-end}
      .ocv .ocv-card[aria-busy=true]{opacity:.68}
      .ocv .ocv-modal-backdrop{position:absolute;inset:0;z-index:10}
      .ocv .ocv-modal{max-height:100%}
      .ocv .ocv-cell-value{overflow-wrap:anywhere}
      .ocv .ocv-badge[data-status=running],.ocv .ocv-badge[data-status=active],.ocv .ocv-badge[data-status=completed]{background:#00ac741e;color:var(--dsw-alias-state-success-primary,#14835c)}
      .ocv .ocv-badge[data-status=failed],.ocv .ocv-badge[data-status=error]{background:#e44e5f18;color:var(--dsw-alias-state-error-primary,#bb354c)}
      .ocv progress{display:block;accent-color:#315cdb;width:100%;height:8px;max-width:100%;margin:6px 0}
      .ocv .ocv-data-grid{grid-template-columns:repeat(auto-fit,minmax(min(142px,100%),1fr))}
      .ocv .ocv-overview-card{padding:14px 16px}
      .ocv .ocv-overview-card h3{margin:0 0 8px}
      .ocv-overview-card .ocv-data-grid{margin:0;grid-template-columns:repeat(auto-fit,minmax(min(112px,100%),1fr))}
      .ocv-overview-card .ocv-data-item{border:none;padding:3px 0;background:none}
      .ocv-overview-card dd{font-size:17px;font-variant-numeric:tabular-nums}
      .ocv .ocv-details{scroll-margin-top:12px;border-color:#315cdb55}
      .ocv .ocv-actions{align-items:center}
      .ocv .ocv-modal-backdrop{grid-template-columns:minmax(0,1fr)}
      .ocv .ocv-modal{min-width:0;max-width:100%;overflow-wrap:anywhere}
      .ocv .ocv-steps{padding-left:20px}
      .ocv .ocv-steps li{margin-bottom:5px;white-space:pre-wrap}
      .ocv .ocv-note{background:#315cdb0c;border-radius:10px;padding:10px 14px}
      .ocv .ocv-note p{margin:4px 0}
      .ocv .ocv-cell-label{display:none}
      @container (max-width: 850px){
        .ocv-inner{padding:calc(14px + var(--dsh-frame-top-clearance,0px)) 14px 24px}
        .ocv .ocv-overview-grid{grid-template-columns:1fr}
        .ocv .ocv-card{padding:15px}
        .ocv .ocv-table :is(table,tbody,tr,td){display:block;width:100%}
        .ocv thead{position:absolute;clip-path:inset(50%);width:1px;height:1px;overflow:hidden}
        .ocv tbody tr{padding:10px 0;border-bottom:1px solid var(--dsw-alias-border-l2,#dee5ef)}
        .ocv .ocv-table td{display:grid;grid-template-columns:minmax(65px,22%) minmax(0,1fr);gap:8px;padding:6px 0;border:0}
        .ocv .ocv-cell-label{display:block;color:var(--dsw-alias-label-secondary,#697b92);font-size:12px;padding-top:4px}
        .ocv .ocv-cell-value{min-width:0}
      }
      @container (max-width: 560px){
        .ocv .ocv-grid{grid-template-columns:1fr;gap:12px}
        .ocv header{margin-bottom:14px}
        .ocv h1{font-size:21px}
        .ocv nav button{padding:6px 8px}
        .ocv .ocv-modal{padding:18px}
        .ocv .ocv-modal-backdrop{padding:10px}
        .ocv .ocv-search label{flex-basis:100%}
        .ocv .ocv-search button{flex:1 0 auto}
      }
    `
    const signedOutTabs = ['login', 'settings', 'about']
    const signedInTabs = ['overview', 'instances', 'create', 'providers', 'tasks', 'settings', 'about']
    function Panel({ t, visible, openUpdate, openExtension }) {
      const [status, setStatus] = React.useState(null), [preferredTab, setTab] = React.useState(saved.tab)
      const [pluginUpdate, setPluginUpdate] = React.useState(null), [pluginUpdateRetry, setPluginUpdateRetry] = React.useState(0)
      const [login, setLogin] = React.useState({ baseUrl: saved.address, mode: 'password', username: '', password: '', token: '', remember: true, allowHTTP: false, captchaId: '', captcha: '' })
      const [captcha, setCaptcha] = React.useState(''), [busy, setBusy] = React.useState(false), [error, setError] = React.useState(''), [toast, setToast] = React.useState('')
      const [instances, setInstances] = React.useState({ list: [], total: 0 }), [providers, setProviders] = React.useState([]), [tasks, setTasks] = React.useState({ list: [], total: 0 }), [overview, setOverview] = React.useState(null)
      const [taskStatus, setTaskStatus] = React.useState(''), [imageSearch, setImageSearch] = React.useState('')
      const [snapshotName, setSnapshotName] = React.useState('')
      const [savePassword, setSavePassword] = React.useState(false), [loading, setLoading] = React.useState(false)
      const [refreshKey, setRefreshKey] = React.useState(0)
      const [loadError, setLoadError] = React.useState(''), [nodeSearch, setNodeSearch] = React.useState('')
      const [search, setSearch] = React.useState(''), [filter, setFilter] = React.useState(''), [page, setPage] = React.useState(1), [providerPage, setProviderPage] = React.useState(1), [providerTotal, setProviderTotal] = React.useState(0), [taskPage, setTaskPage] = React.useState(1)
      const [detail, setDetail] = React.useState(null), [modal, setModal] = React.useState(null), [alias, setAlias] = React.useState(''), [confirmation, setConfirmation] = React.useState(''), [consoleSession, setConsoleSession] = React.useState(null), [remotePath, setRemotePath] = React.useState('')
      const [draft, setDraft] = React.useState({}), [catalog, setCatalog] = React.useState(null), [catalogBusy, setCatalogBusy] = React.useState(false), [sidebar, setSidebar] = React.useState(saved.sidebar)
      const lifetime = React.useRef(null), epoch = React.useRef(0), account = React.useRef(''), locked = React.useRef(false), signingOut = React.useRef(false), catalogRevision = React.useRef(0)
      const connected = Boolean(status?.connected), admin = Boolean(status?.admin)
      const navigateTo = next => {
        if (next !== tab) { setDetail(null); setConsoleSession(null); setModal(null); setError(''); setLoadError(''); setToast(''); setImageSearch('') }
        setTab(next)
      }
      // While the host restores a session, keep its saved management tab intact.
      const tabs = connected ? signedInTabs : signedOutTabs
      const tab = tabs.includes(preferredTab) ? preferredTab : tabs[0]
      const panel = React.useRef(null), detailRef = React.useRef(null), tabId = React.useId()
      React.useLayoutEffect(() => { panel.current.scrollTop = 0 }, [tab])
      React.useLayoutEffect(() => { if (detail?.tab === tab) detailRef.current?.scrollIntoView?.({ block: 'nearest' }) }, [detail?.id, detail?.kind, tab])
      React.useEffect(() => {
        if (!visible || !modal && !consoleSession) return
        const close = event => { if (!locked.current && event.key === 'Escape') { setModal(null); setConsoleSession(null); setError('') } }
        const surface = panel.current
        const background = surface.querySelector('.ocv-inner')
        background.inert = true
        const focus = document.activeElement
        const dialog = surface.querySelector('[role=dialog]')
        if (!dialog?.contains(focus)) dialog?.querySelector('input:not(:disabled),button:not(:disabled)')?.focus()
        window.addEventListener('keydown', close)
        return () => {
          window.removeEventListener('keydown', close)
          background.inert = false
          if (!dialog?.contains(focus)) focus?.focus?.({ preventScroll: true })
        }
      }, [modal, consoleSession, visible])
      React.useEffect(() => {
        const receive = event => {
          if (connected && signedInTabs.includes(event.detail) && !locked.current) {
            setDetail(null); setModal(null); setConsoleSession(null); setToast(''); setError(''); setLoadError(''); setTab(event.detail); setRefreshKey(key => key + 1)
          }
        }
        window.addEventListener('oneclickvirt:open', receive)
        return () => window.removeEventListener('oneclickvirt:open', receive)
      }, [connected])
      const navigateTabs = event => {
        const index = tabs.indexOf(tab)
        const next = { ArrowLeft: (index + tabs.length - 1) % tabs.length, ArrowRight: (index + 1) % tabs.length, Home: 0, End: tabs.length - 1 }[event.key]
        if (next === undefined || locked.current) return
        event.preventDefault()
        navigateTo(tabs[next])
        event.currentTarget.children[next].focus()
      }
      const scopeOf = state => state?.connected ? state.baseUrl + '/' + state.user.id : ''
      const wipe = () => { setInstances({ list: [], total: 0 }); setProviders([]); setTasks({ list: [], total: 0 }); setOverview(null); setDetail(null); setModal(null); setConsoleSession(null); setCatalog(null); setDraft({}); setPage(1); setTaskPage(1); setProviderPage(1); setProviderTotal(0); setNodeSearch(''); setLoadError(''); setSearch(''); setFilter(''); setTaskStatus(''); setSavePassword(false); setSnapshotName(''); setRemotePath(''); setCatalogBusy(false); setImageSearch('') }
      const adopt = data => {
        const scope = scopeOf(data)
        if (scope !== account.current) {
          if (account.current) pendingInstance = null
          ++epoch.current; ++catalogRevision.current; account.current = scope; wipe(); setToast('')
          if (scope) setDraft(saved.drafts[scope] || { instance_type: 'container', cpu: '1', memory: '512', disk: '10' })
        }
        setStatus(data)
        if (data.baseUrl) setLogin(value => ({ ...value, baseUrl: data.baseUrl }))
        return data
      }
      const call = (name, args = {}, signal = lifetime.current?.signal) => api({ action: 'call', name, args }, signal)
      const refreshStatus = async signal => { const revision = epoch.current, data = await api({ action: 'status' }, signal); if (!signal?.aborted && !signingOut.current && revision === epoch.current) adopt(data); return data }
      const errorText = e => Object.hasOwn(dictionaries.en.errors, e.code) ? t('errors.' + e.code) : e.message
      const execute = async work => {
        const signal = lifetime.current?.signal
        if (locked.current || !signal || signal.aborted) return
        locked.current = true; setBusy(true); setError(''); setToast('')
        const revision = epoch.current
        try { return await work() }
        catch (e) {
          if (!signal.aborted && revision === epoch.current) {
            setError(errorText(e))
            if (['UNAUTHORIZED', 'LOGIN_REQUIRED', 'SESSION_CHANGED'].includes(e.code)) await refreshStatus(lifetime.current?.signal).catch(() => {})
          }
        } finally {
          locked.current = false
          if (!signal.aborted) setBusy(false)
        }
      }
      React.useEffect(() => {
        const controller = new AbortController(); lifetime.current = controller
        return () => { ++epoch.current; ++catalogRevision.current; controller.abort() }
      }, [])
      React.useEffect(() => {
        const controller = new AbortController()
        setPluginUpdate(null)
        fetch('https://registry.npmjs.org/dsh-plugin-oneclickvirt/latest', { headers: { Accept: 'application/json' }, signal: controller.signal })
          .then(response => { if (!response.ok) throw new Error('Registry returned HTTP ' + response.status); return response.json() })
          .then(value => {
            if (controller.signal.aborted) return
            if (value.name !== 'dsh-plugin-oneclickvirt' || typeof value.version !== 'string') throw new Error('Invalid npm release metadata')
            const comparison = compareVersions(value.version, packageVersion)
            if (comparison === null) throw new Error('Invalid plugin version')
            setPluginUpdate(comparison > 0 ? { latest: value.version } : { latest: '' })
          })
          .catch(() => { if (!controller.signal.aborted) setPluginUpdate({ error: true }) })
        return () => controller.abort()
      }, [pluginUpdateRetry])
      React.useEffect(() => { saved.tab = preferredTab; persist() }, [preferredTab])
      React.useEffect(() => {
        if (!account.current || !draft.instance_type) return
        // Only creation choices are persisted in browser storage. Credentials
        // and account data are never copied into this preference record.
        saved.drafts[account.current] = draft
        const keys = Object.keys(saved.drafts); if (keys.length > 12) delete saved.drafts[keys[0]]
        persist()
      }, [draft])
      React.useEffect(() => {
        if (!visible) return
        const controller = new AbortController()
        refreshStatus(controller.signal).catch(e => { if (!controller.signal.aborted) setError(errorText(e)) })
        return () => controller.abort()
      }, [visible])
      React.useEffect(() => {
        if (!connected || !visible) return
        const controller = new AbortController(), revision = epoch.current
        let running = false, initial = true
        const load = async () => {
          if (running || signingOut.current) return
          running = true
          try {
            const name = ({ overview: 'get_system_status', instances: 'list_instances', providers: 'list_providers', create: 'list_providers', tasks: 'tasks' })[tab]
            if (!name) return
            if (initial) { setLoading(true); setLoadError('') }
            const data = await call(name, tab === 'overview' ? {} : tab === 'instances' ? { page, pageSize: 20, name: search, status: filter } : { page: tab === 'tasks' ? taskPage : providerPage, pageSize: 20, ...(tab === 'tasks' ? { status: taskStatus } : {}) }, controller.signal)
            if (controller.signal.aborted || revision !== epoch.current) return
            setLoadError('')
            const count = data?.total ?? rows(data).length
            if (tab !== 'overview' && !rows(data).length) {
              const last = Math.max(1, Math.ceil(count / 20))
              if (tab === 'instances' && page > last) setPage(last)
              if (tab === 'tasks' && taskPage > last) setTaskPage(last)
              if (['providers', 'create'].includes(tab) && providerPage > last) setProviderPage(last)
            }
            if (tab === 'overview') setOverview(data)
            else if (tab === 'instances') setInstances({ list: rows(data), total: data?.total ?? rows(data).length })
            else if (tab === 'tasks') {
              setTasks({ list: rows(data), total: data?.total ?? rows(data).length })
              setDetail(old => {
                if (old?.tab !== 'tasks' || old.kind !== 'task') return old
                const fresh = rows(data).find(row => row.id === old.id)
                return fresh ? { ...old, data: { ...old.data, ...fresh, progressLogs: fresh.progressLogs?.length ? fresh.progressLogs : old.data.progressLogs } } : old
              })
            }
            else { setProviders(rows(data)); setProviderTotal(data?.total ?? rows(data).length) }
          } catch (e) {
            if (!controller.signal.aborted && revision === epoch.current) {
              setLoadError(errorText(e))
              if (['UNAUTHORIZED', 'LOGIN_REQUIRED', 'SESSION_CHANGED'].includes(e.code)) await refreshStatus(controller.signal).catch(() => {})
            }
          } finally { running = false; initial = false; if (!controller.signal.aborted) setLoading(false) }
        }
        load(); const timer = setInterval(load, 10000)
        return () => { controller.abort(); clearInterval(timer) }
      }, [connected, status?.baseUrl, status?.user?.id, admin, visible, tab, page, taskPage, providerPage, search, filter, taskStatus, refreshKey])
      // The administrator list omits the step log. Keep the open task in
      // sync even when a status change moves it off the filtered list.
      React.useEffect(() => {
        if (!visible || !connected || !admin || tab !== 'tasks' || detail?.kind !== 'task') return
        const id = detail.id, controller = new AbortController()
        let running = false
        const timer = setInterval(async () => {
          if (running) return
          running = true
          try {
            const data = await call('get_task_detail', { task_id: id }, controller.signal)
            if (!controller.signal.aborted) setDetail(old => old?.kind === 'task' && old.id === id ? { ...old, data } : old)
          } catch (e) {
            if (!controller.signal.aborted) setLoadError(errorText(e))
          } finally { running = false }
        }, 10000)
        return () => { controller.abort(); clearInterval(timer) }
      }, [visible, connected, admin, tab, detail?.kind, detail?.id])
      const selectedProvider = providers.find(row => String(row.id) === draft.provider_id)
      const types = supportedTypes(selectedProvider, admin)
      const allowed = types.includes(draft.instance_type)
      React.useEffect(() => {
        if (!connected || !visible || tab !== 'create') return
        if (!draft.provider_id || !allowed) { setCatalog(null); setCatalogBusy(false); return }
        const controller = new AbortController(), revision = ++catalogRevision.current, currentEpoch = epoch.current
        setCatalog(null); setCatalogBusy(true)
        call('catalog', { provider_id: Number(draft.provider_id), instance_type: draft.instance_type || 'container' }, controller.signal).then(value => {
          if (!controller.signal.aborted && revision === catalogRevision.current && currentEpoch === epoch.current) setCatalog(value)
        }).catch(e => { if (!controller.signal.aborted && revision === catalogRevision.current && currentEpoch === epoch.current) setError(errorText(e)) }).finally(() => { if (!controller.signal.aborted && revision === catalogRevision.current) setCatalogBusy(false) })
        return () => controller.abort()
      }, [connected, visible, tab, draft.provider_id, draft.instance_type, allowed, refreshKey])
      const button = (text, onClick, options = {}) => h('button', { type: 'button', disabled: busy, onClick, ...options }, text)
      const check = (text, checked, set) => h('label', { className: 'ocv-check' }, h('input', { type: 'checkbox', checked, onChange: e => set(e.target.checked) }), text)
      const json = data => h('pre', { tabIndex: 0 }, JSON.stringify(data, null, 2))
      const fieldTitle = key => {
        const leaf = String(key).split('.').at(-1)
        return Object.hasOwn(dictionaries.en.fields, leaf) ? t('fields.' + leaf) :
          leaf.replace(/([a-z0-9])([A-Z])/g, '$1 $2').replace(/[_-]/g, ' ').replace(/^./, value => value.toUpperCase())
      }
      const statusLabel = value => {
        const raw = String(value || 'unknown').toLowerCase()
        return Object.hasOwn(dictionaries.en.statuses, raw) ? t('statuses.' + raw) : raw
      }
      const badge = value => h('span', { className: 'ocv-badge', 'data-status': value }, statusLabel(value))
      const formattedDate = value => !value || !Number.isFinite(Date.parse(value)) ? '—' : new Date(value).toLocaleString()
      const durationSeconds = value => {
        if (typeof value === 'number') return Number.isFinite(value) && value >= 0 ? value : null
        const source = String(value ?? '').trim()
        if (!source) return null
        const token = /(\d+(?:\.\d+)?)(ns|us|µs|μs|ms|s|m|h|d)/y
        const unit = { ns: 1e-9, us: 1e-6, 'µs': 1e-6, 'μs': 1e-6, ms: 1e-3, s: 1, m: 60, h: 3600, d: 86400 }
        let cursor = 0, total = 0
        while (cursor < source.length) {
          token.lastIndex = cursor
          const match = token.exec(source)
          if (!match) return null
          total += Number(match[1]) * unit[match[2]]
          cursor = token.lastIndex
        }
        return Number.isFinite(total) ? total : null
      }
      const formattedDuration = value => {
        const seconds = durationSeconds(value)
        if (seconds === null) return String(value)
        let remaining = Math.floor(seconds)
        const parts = []
        for (const [size, unit] of [[86400, t('durationDays')], [3600, t('durationHours')], [60, t('durationMinutes')], [1, t('durationSeconds')]]) {
          const count = Math.floor(remaining / size)
          remaining %= size
          if (count > 0 || size === 1 && parts.length === 0) parts.push(unit.replace('{n}', count))
          if (parts.length === 3) break
        }
        return parts.join(' ')
      }
      const percent = value => Number.isFinite(value) ? Number(value.toFixed(2)) + '%' : '—'
      const size = bytes => Number.isFinite(bytes) ? Math.round(bytes / 1048576) + ' MB' : '—'
      const message = value => {
        if (typeof value !== 'string') return ''
        const [key, ...params] = value.replace(/^step\./, '').split(':')
        return Object.hasOwn(dictionaries.en.steps, key) ? t('steps.' + key).replace(/\{(?:n|name)\}/g, () => params.join(':')) : value
      }
      const taskName = row => {
        const key = String(row.taskType || row.type || 'task').replaceAll('-', '_')
        return Object.hasOwn(dictionaries.en.taskNames, key) ? t('taskNames.' + key) : fieldTitle(key)
      }
      const fieldValue = (key, value) => {
        if (value === null || value === undefined || value === '') return '—'
        if (typeof value === 'boolean') return t(value ? 'yes' : 'no')
        if (key === 'allowedNetworkTypes' && Array.isArray(value)) return value.map(type => Object.hasOwn(dictionaries.en.networks, type) ? t('networks.' + type) : type).join(', ') || '—'
        if (Array.isArray(value)) return value.map(item => typeof item === 'object' ? item?.name || item?.id : item).filter(Boolean).join(', ') || '—'
        if (key.endsWith('Slots') && value === -1) return t('unlimited')
        if (key.endsWith('At') || key === 'timestamp') return formattedDate(value)
        if (key === 'uptime') return formattedDuration(value)
        if (['status', 'healthStatus', 'providerStatus', 'agentRuntimeStatus'].includes(key)) return statusLabel(value)
        if (['cpuUsage', 'diskUsage', 'memoryUsage', 'progress'].includes(key)) return percent(value)
        if (key === 'statusMessage') return message(value)
        if (key === 'taskType') return taskName({ taskType: value })
        if (key === 'instanceType' && ['container', 'vm'].includes(value)) return t(value)
        if (key === 'networkType' && Object.hasOwn(dictionaries.en.networks, value)) return t('networks.' + value)
        return String(value)
      }
      const flattenFields = (data, depth = 0) => Object.entries(data || {}).flatMap(([key, value]) => {
        if (value == null || value === '' || value === '[redacted]' || key === 'progressLogs' || /(?:html|config|capabilities|^uuid$)/i.test(key)) return []
        if (typeof value === 'object' && !Array.isArray(value)) return depth < 2 ? flattenFields(value, depth + 1) : []
        if (typeof value === 'string' && /^[\[{]/.test(value.trim())) return []
        return [[key, fieldValue(key, value)]]
      })
      const rawDetails = data => h('details', { className: 'ocv-raw' }, h('summary', null, t('rawData')), json(data))
      const dataView = (data, raw = true, keys) => {
        const fields = flattenFields(keys ? Object.fromEntries(keys.map(key => [key, data?.[key]])) : data)
        return h(React.Fragment, null, fields.length ? h('dl', { className: 'ocv-data-grid' },
          ...fields.map(([key, value], index) => h('div', { className: 'ocv-data-item', key: key + index },
            h('dt', null, fieldTitle(key)), h('dd', null, value)))) : h('p', { className: 'ocv-empty' }, t('empty')),
        raw && rawDetails(data))
      }
      const table = (type, headers, content) => h('div', { className: 'ocv-table', 'data-table': type }, content.length ? h('table', null,
        h('thead', null, h('tr', null, ...headers.map(text => h('th', { key: text, scope: 'col' }, text)))),
        h('tbody', null, ...content.map(([key, ...cells]) => h('tr', { key }, ...cells.map((cell, i) =>
          h('td', { key: headers[i] }, h('span', { className: 'ocv-cell-label', 'aria-hidden': true }, headers[i]), h('div', { className: 'ocv-cell-value' }, cell)))))))
        : h('p', { className: 'ocv-empty' }, t('empty')))
      const stack = (...items) => h(React.Fragment, null, ...items)
      const identityCell = row => stack(button(display(row), () => inspect(row), { className: 'ocv-link' }),
        h('small', null, (row.alias ? original(row) + ' · ' : '') + '#' + row.id), h('small', null, row.providerName || row.provider || row.providerType || ''))
      const resources = row => stack((row.cpu ?? '—') + ' CPU / ' + (row.memory ?? '—') + ' MB',
        row.disk != null && h('small', null, fieldTitle('disk') + ' · ' + row.disk),
        h('small', null, row.publicIP || row.publicIPv6 || row.ipAddress || row.privateIP || ''))
      const overviewView = data => {
        const { statistics, systemStatus, instances, resourceUsage, recentInstances, recentUsers, usedQuota, totalQuota, user, ...other } = data || {}
        const groups = Object.entries({ statistics, instances, systemStatus, quota: { usedQuota, totalQuota }, resourceUsage, overview: other })
          .filter(([, fields]) => fields && typeof fields === 'object' && flattenFields(fields).length)
        return stack(
          h('div', { className: 'ocv-overview-grid' }, ...groups.map(([key, value]) =>
            h('section', { className: 'ocv-overview-card', key }, h('h3', null, fieldTitle(key)), dataView(value, false)))),
          rows(recentInstances).length > 0 && stack(h('h3', null, fieldTitle('recentInstances')),
            table('recent', [t('name'), t('status'), t('resources')], rows(recentInstances).map(row => [row.id, identityCell(row), badge(row.status), resources(row)]))),
          admin && rows(recentUsers).length > 0 && stack(h('h3', null, fieldTitle('recentUsers')),
            table('users', [fieldTitle('id'), t('username'), fieldTitle('createdAt')], rows(recentUsers).map(row => [row.id, '#' + row.id, row.username, formattedDate(row.createdAt)]))),
          !groups.length && !rows(recentInstances).length && !rows(recentUsers).length && h('p', { className: 'ocv-empty' }, t('empty')),
          rawDetails(data))
      }
      const metricView = data => {
        const metrics = Array.isArray(data) ? data : data?.metrics
        if (data == null || metrics === null || Array.isArray(metrics) && !metrics.length) return h('p', { className: 'ocv-empty' }, t('noMetrics'))
        if (!Array.isArray(metrics)) return dataView(data)
        return stack(table('metrics', [t('name'), fieldTitle('cpuUsage'), t('memory'), fieldTitle('disk')], metrics.slice(-24).reverse().map((row, i) => [
          i, stack('#' + row.instance_id, h('small', null, formattedDate(row.timestamp))), percent(row.cpu_percent),
          size(row.memory_used) + ' / ' + size(row.memory_total), data.disk_monitoring_enabled === false ? '—' : size(row.disk_used) + ' / ' + size(row.disk_total),
        ])), metrics.length > 24 && h('p', { className: 'ocv-help' }, t('latestMetrics')))
      }
      const taskSteps = row => stack(
        dataView(row, false, ['taskType', 'instanceId', 'instanceName', 'providerName', 'userName', 'status', 'progress', 'remainingTime', 'queuePosition', 'estimatedWaitTime', 'createdAt', 'startedAt', 'completedAt', 'errorMessage', 'cancelReason']),
        row.progressLogs?.length > 0 && h('ol', { className: 'ocv-steps' }, ...row.progressLogs.map((log, i) => h('li', { key: i },
          h('small', null, [log.time, percent(log.progress)].filter(Boolean).join(' · ') + ' '), message(log.message)))))
      const taskTable = list => table('tasks', [t('task'), t('status'), t('progress'), t('details')], list.map(row => [
        row.id, stack(taskName(row), h('small', null, '#' + row.id + ' · ' + (row.instanceName || row.instanceId || row.providerName || ''))),
        badge(row.status), stack(h('progress', { max: 100, value: Number(row.progress) || 0, 'aria-label': t('progress') }), percent(row.progress),
          row.remainingTime > 0 && h('small', null, t('remaining').replace('{n}', row.remainingTime))),
        stack(h('div', null, row.errorMessage || message(row.statusMessage) || row.message || statusLabel(row.status)),
          h('div', { className: 'ocv-row' },
            button(t('details'), () => execute(async () => {
              const data = admin ? await call('get_task_detail', { task_id: row.id }) : row
              setDetail({ tab, kind: 'task', id: row.id, data })
            })),
            row.canCancel && button(t('cancelTask'), () => setModal({ action: 'cancel_task', row }), { className: 'ocv-danger' }),
            row.instanceId && tab === 'tasks' && button(t('viewInstance'), () => inspect({ id: row.instanceId }))))
      ]))
      const providerView = row => dataView(row, true, ['name', 'type', 'status', 'healthStatus', 'agentRuntimeStatus', 'architecture', 'region', 'country', 'city', 'networkType', 'allowedNetworkTypes', 'containerEnabled', 'container_enabled', 'vmEnabled', 'vm_enabled', 'availableContainerSlots', 'availableVMSlots', 'instanceCount', 'currentContainerCount', 'currentVMCount', 'nodeCpuCores', 'nodeMemoryTotal', 'nodeDiskTotal', 'availableCpuCores', 'availableMemory', 'availableDisk', 'cpu', 'memory', 'disk', 'allocatedCpuCores', 'allocatedMemory', 'allocatedDisk', 'usedTraffic', 'cpuUsage', 'memoryUsage', 'runningTasksCount', 'description'])
      const instanceView = row => dataView({ ...row, instanceType: row.instanceType || row.instance_type || row.type, providerId: row.providerId ?? row.provider_id, providerName: row.providerName || row.provider }, true, ['name', 'alias', 'status', 'instanceType', 'providerName', 'providerType', 'providerId', 'osType', 'image', 'cpu', 'memory', 'disk', 'bandwidth', 'networkType', 'publicIP', 'publicIPv6', 'privateIP', 'ipv6Address', 'username', 'sshPort', 'hasSshMapping', 'createdAt', 'expiresAt', 'frozenReason', 'trafficOperationLockMessage'])
      const consoleButton = id => button(t('openConsole'), () => execute(async () => {
        const info = await api({ action: 'console', instance_id: Number(id) }, lifetime.current.signal)
        const candidate = (info?.capabilities || []).find(item => item.protocol === 'web' && item.available && item.webURL)
        if (!candidate) {
          const protocols = (info?.capabilities || []).filter(item => item.available && item.protocol !== 'unsupported').map(item => item.protocol.toUpperCase())
          setConsoleSession({ id, error: protocols.length ? t('consoleOther') + ' · ' + protocols.join(' / ') : info?.reason || t('noConsole') })
          return
        }
        const target = new URL(candidate.webURL, status.baseUrl + '/')
        const controller = new URL(status.baseUrl)
        const expectedPath = new RegExp('^/api/v1/' + (admin ? 'admin' : 'user') + '/instances/' + Number(id) + '/console/web/[a-zA-Z0-9_-]+/$')
        if (target.origin !== controller.origin || target.username || target.password || !expectedPath.test(target.pathname) || target.search || target.hash) throw new Error(t('consoleUnavailable'))
        target.pathname = controller.pathname.replace(/\/$/, '') + target.pathname
        setConsoleSession({ url: target.href, expiresAt: candidate.webExpiresAt || '', id })
      }), { className: 'ocv-primary' })
      const pager = (current, set, total) => total > 20 && h('div', { className: 'ocv-actions' }, button(t('previous'), () => set(current - 1), { disabled: busy || current <= 1 }), h('span', null, current + ' / ' + Math.max(1, Math.ceil(total / 20))), button(t('next'), () => set(current + 1), { disabled: busy || current * 20 >= total }))
      const updateDraft = (key, value) => {
        if (String(draft[key] ?? '') === String(value)) return
        if (key === 'provider_id' || key === 'instance_type') {
          ++catalogRevision.current; setCatalog(null); setCatalogBusy(false); setImageSearch(''); setError('')
          const node = key === 'provider_id' ? providers.find(row => String(row.id) === value) : selectedProvider
          const choices = supportedTypes(node, admin)
          setDraft(old => ({ ...old, [key]: value, instance_type: key === 'instance_type' ? value :
            choices.includes(old.instance_type) ? old.instance_type : choices[0] || 'container',
            network_type: '', image_id: '', cpu_id: '', memory_id: '', disk_id: '', bandwidth_id: '' }))
        } else setDraft(old => ({ ...old, [key]: value }))
      }
      React.useEffect(() => {
        if (toast || error && !modal) panel.current?.scrollTo?.(0, 0)
      }, [toast, error, modal])
      const signIn = event => {
        event.preventDefault()
        execute(async () => {
          const result = await api({ action: 'login', ...login }, lifetime.current.signal)
          // Canonical URL only. Never store user-entered credentials in a URL.
          saved.address = result.baseUrl; persist()
          setLogin(old => ({ ...old, password: '', token: '', captcha: '', captchaId: '' })); setCaptcha('')
          adopt(result); navigateTo('overview')
        })
      }
      const signOut = () => execute(async () => {
        const signal = lifetime.current.signal
        signingOut.current = true; ++epoch.current; ++catalogRevision.current
        try {
          const result = await api({ action: 'logout' }, signal)
          adopt(result); navigateTo('login'); setLogin(old => ({ ...old, password: '', token: '', captcha: '', captchaId: '' })); setCaptcha('')
          setError(result.remoteTokenRevoked ? '' : t('revokeWarning'))
        } catch (e) { if (!signal.aborted) setError(errorText(e)) }
        finally { signingOut.current = false }
      })
      const inspect = row => { navigateTo('instances'); return execute(async () => { const revision = epoch.current, data = await call('get_instance_detail', { instance_id: row.id }); if (revision === epoch.current) setDetail({ tab: 'instances', id: row.id, data }) }) }
      React.useEffect(() => {
        if (!visible || !connected || tab !== 'instances' || !pendingInstance || busy) return
        const target = pendingInstance
        pendingInstance = null
        inspect({ id: target })
      }, [visible, connected, tab, refreshKey, busy])
      const doMutation = () => execute(async () => {
        const chosen = modal, revision = epoch.current
        if (chosen.action === 'create_snapshot') {
          const result = await call('create_snapshot', { instance_id: chosen.row.id, name: snapshotName.trim(), confirm: true })
          if (revision !== epoch.current) return
          setModal(null); setSnapshotName(''); navigateTo('tasks'); setTaskStatus(''); setTaskPage(1)
          setToast(t('submitted') + (result?.taskId ? ' · #' + result.taskId : ''))
          return
        }
        if (chosen.action === 'cancel_task') {
          await call('cancel_task', { task_id: chosen.row.id, confirm: true })
          setModal(null); setDetail(null); setToast(t('cancelRequested')); setRefreshKey(value => value + 1)
          return
        }
        if (['register_exec_host', 'unregister_exec_host'].includes(chosen.action)) {
          const result = await call(chosen.action, { instance_id: chosen.row.id, confirm: true })
          await refreshStatus(lifetime.current.signal)
          setModal(null); setToast(result.registered ? t('execRegistered') + ' · ' + result.name : t('execRemoved'))
          return
        }
        if (chosen.action === 'delete_instance' && confirmation !== original(chosen.row)) return
        await call(chosen.action, { instance_id: chosen.row.id, ...(chosen.action === 'delete_instance' ? { confirm: true } : chosen.action === 'instance_alias' ? { alias } : {}) })
        if (revision !== epoch.current) return
        if (chosen.action === 'instance_alias') {
          setInstances(old => ({ ...old, list: old.list.map(row => row.id === chosen.row.id ? { ...row, alias } : row) }))
          if (detail?.id === chosen.row.id) setDetail(old => ({ ...old, data: { ...old.data, alias } }))
          setToast(t('saved'))
        } else {
          setDetail(null); navigateTo('tasks'); setTaskStatus(''); setTaskPage(1); setToast(t('submitted'))
        }
        setRefreshKey(value => value + 1); setModal(null)
      })
      const review = event => {
        event.preventDefault()
        if (!canCreate || busy || loadError) return
        setError('')
        setModal({ action: 'create_instance', row: selectedProvider, image: selectedImage })
      }
      const create = () => execute(async () => {
        const images = rows(catalog?.images), image = images.find(row => String(row.id) === draft.image_id)
        if (!image || image !== modal.image || selectedProvider?.id !== modal.row.id || !canCreate || loadError) throw new Error(t('selectImage'))
        if (!imageResourceRequirements(image, draft, catalog?.configuration, admin).ready) throw new Error(t('resourceMinimumMismatch'))
        const args = { provider_id: Number(draft.provider_id), instance_type: draft.instance_type }
        if (draft.network_type) args.network_type = draft.network_type
        if (admin) Object.assign(args, { image: image.name, cpu: Number(draft.cpu), memory: Number(draft.memory), disk: Number(draft.disk), ...(draft.name ? { name: draft.name } : {}), ...(draft.user_id ? { user_id: Number(draft.user_id) } : {}), ...(draft.bandwidth ? { bandwidth: Number(draft.bandwidth) } : {}) })
        else Object.assign(args, { image_id: image.id, cpu_id: draft.cpu_id, memory_id: draft.memory_id, disk_id: draft.disk_id, bandwidth_id: draft.bandwidth_id, description: draft.description || '' })
        const revision = epoch.current
        const result = await call('create_instance', args)
        if (revision === epoch.current) {
          navigateTo('tasks'); setTaskPage(1); setTaskStatus('')
          const taskId = result?.taskId ?? result?.task?.id
          setToast(t('submitted') + (taskId ? ' · #' + taskId : ''))
        }
      })
      const suggestedRemotePath = row => {
        const username = String(row?.username || 'root').replace(/[\\/\0-\x1f]/g, '') || 'root'
        const osType = String(row?.osType || row?.os_type || '').toLowerCase()
        if (osType.includes('windows')) return 'C:\\Users\\' + username
        if (osType.includes('macos') || osType.includes('darwin')) return '/Users/' + username
        return username === 'root' ? '/root' : '/home/' + username
      }
      const openRemoteWorkspace = (row, native = false) => {
        setSavePassword(false); setRemotePath(suggestedRemotePath(row)); setError('')
        setModal({ action: 'remote_workspace', row, native })
      }
      const prepareRemoteWorkspace = () => execute(async () => {
        const chosen = modal
        const args = { instance_id: Number(chosen.row.id), remote_path: remotePath.trim(), confirm: true }
        const result = chosen.native
          ? await api({ action: 'native_workspace', ...args, challenge: chosen.trust?.challenge }, lifetime.current.signal)
          : await call('prepare_remote_workspace', { ...args, mode: 'remote', use_password: savePassword })
        if (result?.challenge) { setModal({ ...chosen, trust: result }); return }
        if (result?.currentMachineChanged || result?.currentChatChanged) throw new Error('DSH Remote reported an unexpected context switch')
        setModal(null)
        setToast(t(result.workspaceRegistered ? 'remoteWorkspaceReady' : 'remoteMirrorReady') + ' · ' + result.title +
          (chosen.native ? '\n' + t(result.enforcement === 'full' ? 'sandboxFull' : 'sandboxLimited') : ''))
        await refreshStatus(lifetime.current.signal)
      })
      const imageOptions = rows(catalog?.images)
      const filteredImages = imageOptions.filter(row => [row.name, row.displayName, row.osType, row.architecture].join(' ').toLowerCase().includes(imageSearch.trim().toLowerCase()))
      const missingSpecs = !admin && catalog ? ['cpu', 'memory', 'disk', 'bandwidth'].filter(key => !catalog.configuration?.[key + 'Specs']?.length) : []
      const warningKey = code => {
        if (code === 'requires_cgroup_v1') return 'cgroupV1'
        if (code === 'idroid_display_unavailable') return 'idroidDisplay'
        return ''
      }
      const selectedImage = imageOptions.find(row => String(row.id) === draft.image_id)
      const imageTimeouts = [['imageImport', selectedImage?.imageImportTimeoutSeconds], ['imageInit', selectedImage?.instanceInitTimeoutSeconds], ['imageBoot', selectedImage?.guestBootTimeoutSeconds]]
        .filter(([, seconds]) => Number.isInteger(seconds) && seconds > 0 && seconds <= 172800)
        .map(([label, seconds]) => t(label) + ' ' + seconds)
      const imageRequirements = imageResourceRequirements(selectedImage, draft, catalog?.configuration, admin)
      const networks = [...new Set([selectedProvider?.networkType || 'nat_ipv4', ...(selectedProvider?.allowedNetworkTypes || [])])].filter(key => Object.hasOwn(dictionaries.en.networks, key))
      const specsReady = admin ? ['cpu', 'memory', 'disk'].every(key => Number.isSafeInteger(Number(draft[key])) && Number(draft[key]) > 0) :
        ['cpu', 'memory', 'disk', 'bandwidth'].every(key => catalog?.configuration?.[key + 'Specs']?.some(spec => String(spec.id) === draft[key + '_id']))
      const incompleteImage = !admin && selectedImage?.missingMinimums
      const canCreate = allowed && Boolean(selectedImage) && !incompleteImage && specsReady && imageRequirements.ready && !catalogBusy && (!draft.network_type || networks.includes(draft.network_type))
      const minimumDraft = () => {
        const patch = {}
        for (const [key, min, sizeKey] of [['cpu', imageRequirements.minimumCpu, 'cores'], ['memory', imageRequirements.minimumMemoryMB, 'sizeMB'], ['disk', imageRequirements.minimumDiskMB, 'sizeMB']]) {
          if (!min) continue
          if (admin) {
            const value = key === 'disk' ? Math.ceil(min / 1024) : min
            if (!(Number(draft[key]) >= value)) patch[key] = String(value)
          } else {
            const choices = catalog?.configuration?.[key + 'Specs'] || []
            const adequate = choices.filter(item => item[sizeKey] >= min).sort((a, b) => a[sizeKey] - b[sizeKey])
            if (!adequate.length) return null
            if (!adequate.some(item => String(item.id) === draft[key + '_id'])) patch[key + '_id'] = String(adequate[0].id)
          }
        }
        return patch
      }
      const minimum = selectedImage && !incompleteImage && !imageRequirements.ready && minimumDraft()
      const specKeys = ['cpu', 'memory', 'disk', 'bandwidth']
      const specLabel = key => t(!admin && ['memory', 'disk'].includes(key) ? key + 'Spec' : key)
      const choices = key => catalog?.configuration?.[key + 'Specs'] || []
      const reviewCreation = () => h('dl', { className: 'ocv-data-grid' }, ...[
        [t('instanceType'), t(draft.instance_type)],
        [t('image'), [selectedImage?.displayName || selectedImage?.name, selectedImage?.architecture].filter(Boolean).join(' · ')],
        ...specKeys.map(key => [specLabel(key), admin ? draft[key] : choices(key).find(item => String(item.id) === draft[key + '_id'])?.name]),
        [t('network'), draft.network_type ? t('networks.' + draft.network_type) : t('networkDefault')],
        ...(admin ? [[t('name'), draft.name], [t('user_id'), draft.user_id]] : [[t('description'), draft.description]]),
      ].filter(([, value]) => value).map(([label, value]) =>
        h('div', { className: 'ocv-data-item', key: label }, h('dt', null, label), h('dd', null, value))))
      const creationFields = admin ? h('div', { className: 'ocv-grid' }, ...['name', 'cpu', 'memory', 'disk', 'bandwidth', 'user_id'].map(key => field(t(key), draft[key], value => updateDraft(key, value), { name: key, type: ['name'].includes(key) ? 'text' : 'number', min: key === 'name' ? undefined : 1, required: ['cpu', 'memory', 'disk'].includes(key) }))) : h('div', { className: 'ocv-grid' }, ...specKeys.map(key => select(specLabel(key), draft[key + '_id'], value => updateDraft(key + '_id', value), choices(key).map(row => [row.id, row.name]), catalogBusy || !choices(key).length)), field(t('description'), draft.description, value => updateDraft('description', value), { maxLength: 500 }))
      const showSection = (kind, page = 1) => execute(async () => {
        const current = detail
        const args = { instance_id: current.id, ...(kind === 'list_snapshots' ? { page, pageSize: 20 } : {}) }
        const result = await call(kind, args)
        setDetail(old => old === current ? { ...old, kind, result, page } : old)
      })
      const detailSection = item => {
        const result = item.result
        if (item.kind === 'get_metrics') return metricView(result)
        if (item.kind === 'list_ports') return table('ports', [t('protocol'), t('mapping'), t('status')], rows(result).map(row => [
          row.id, (row.isSsh || row.isSSH ? 'SSH · ' : '') + row.protocol, row.hostPort + (row.hostPortEnd > row.hostPort ? '–' + row.hostPortEnd : '') + ' → ' + row.guestPort + (row.guestPortEnd > row.guestPort ? '–' + row.guestPortEnd : ''), badge(row.status)]))
        if (item.kind === 'list_snapshots') return stack(
          button(t('tools.create_snapshot'), () => { setSnapshotName(''); setModal({ action: 'create_snapshot', row: item.data }) },
            { disabled: busy || item.data.trafficOperationLocked || item.data.isFrozen }),
          table('snapshots', [t('name'), t('status'), fieldTitle('createdAt')], rows(result).map(row => [
          row.id, row.name || '#' + row.id, badge(row.status), formattedDate(row.createdAt)])),
          result?.total > 20 && pager(item.page, page => showSection(item.kind, page), result.total))
        if (item.kind === 'get_instance_logs') return stack(h('p', { className: 'ocv-help' }, t('logsHint')), taskTable(rows(result?.tasks)))
        return instanceView(item.data)
      }
      const panelLink = id => h('a', { href: status.baseUrl + '/#/' + (admin ? 'admin/instances' : 'user/instances/' + id), target: '_blank', rel: 'noreferrer noopener' }, t('openPanel'))
      const detailView = item => {
        const row = item.data
        const canConnect = Boolean(row?.username) && row?.status === 'running' && !row.isFrozen && !row.trafficOperationLocked
        const registered = status.execHostInstances?.includes(item.id)
        const instance = item.tab === 'instances' && item.kind !== 'task'
        return h('section', { className: 'ocv-card ocv-details', ref: detailRef, 'aria-label': t('details') },
          h('div', { className: 'ocv-row ocv-between' }, h('h2', null, (item.kind === 'task' ? taskName(row) : instance ? display(row) : t('details')) + (item.id ? ' · #' + item.id : '')), button(t('close'), () => setDetail(null))),
          instance && stack(h('div', { className: 'ocv-row' },
            consoleButton(item.id),
            status.nativeWorkspaceAvailable && button(t('nativeWorkspace'), () => openRemoteWorkspace(row, true), { disabled: busy || !canConnect }),
            status.remoteWorkspaceAvailable && button(t('remoteSandbox'), () => openRemoteWorkspace(row), { disabled: busy || !canConnect }),
            !status.nativeWorkspaceAvailable && !status.remoteWorkspaceAvailable && button(t('enableExec'), openExtension),
            panelLink(item.id)),
            !canConnect && h('p', { className: 'ocv-help' }, t('unavailableSSH')),
            h('details', { className: 'ocv-remote', open: !status.nativeWorkspaceAvailable && !status.remoteWorkspaceAvailable || registered },
              h('summary', null, t('remoteSetup')),
              h('p', { className: 'ocv-help' }, t(status.nativeWorkspaceAvailable ? 'nativeHint' : 'remoteUnavailableHint')),
              h('div', { className: 'ocv-row' },
                status.execHostAvailable && button(t(registered ? 'removeExec' : 'addExec'), () => setModal({ action: registered ? 'unregister_exec_host' : 'register_exec_host', row }), { disabled: busy || !registered && !canConnect }),
                h('a', { href: 'https://www.spiritlhl.net/guide/oneclickvirt/oneclickvirt_advanced_install.html#deepseek-harness-plugin', target: '_blank', rel: 'noopener noreferrer' }, t('installation')))),
            h('div', { className: 'ocv-actions' }, ...[['info','details'], ['list_ports','ports'], ['list_snapshots','snapshots'], ['get_metrics','metrics'], ['get_instance_logs','diagnostics']].map(([kind, key]) =>
              button(t(key), () => kind === 'info' ? inspect(row) : showSection(kind), { key, 'aria-pressed': (item.kind || 'info') === kind }))),
            detailSection(item)),
          !instance && (item.kind === 'task' ? taskSteps(row) : item.kind === 'metrics' ? metricView(row) : item.kind === 'provider' ? providerView(row) : dataView(row)))
      }
      const consoleDialog = consoleSession ? h('div', { className: 'ocv-modal-backdrop' },
        h('section', { className: 'ocv-modal ocv-console-modal', role: 'dialog', 'aria-modal': true, 'aria-label': t('openConsole') },
          h('div', { className: 'ocv-row ocv-between' },
            h('h2', null, t('openConsole') + (consoleSession.id ? ' · #' + consoleSession.id : '')),
            button(t('close'), () => setConsoleSession(null))),
          consoleSession.error
            ? stack(h('p', { className: 'ocv-error', role: 'alert' }, consoleSession.error), panelLink(consoleSession.id))
            : h(React.Fragment, null,
                h('p', { className: 'ocv-help' }, t('consoleTicketHint')),
                h('iframe', { className: 'ocv-console-frame', title: t('openConsole'), src: consoleSession.url, referrerPolicy: 'no-referrer', allow: 'clipboard-read; clipboard-write; fullscreen' }))),
      ) : null
      return h('div', { className: 'ocv', ref: panel }, h('style', null, css), h('div', { className: 'ocv-inner' },
        h('header', null, h('div', { className: 'ocv-brand' }, h('div', { className: 'ocv-mark' }, h(Icon)), h('div', null, h('h1', null, 'OneClickVirt'), h('small', null, t('subtitle')))), h('div', { className: 'ocv-row' }, h('span', { className: 'ocv-badge' }, connected ? status.user.username + ' · ' + status.user.userType : t('notConnected')), connected && button(t('logout'), signOut))),
        h('nav', { role: 'tablist', 'aria-label': t('panel'), onKeyDown: navigateTabs },
          ...tabs.map(name => button(t(name), () => navigateTo(name), {
            key: name, id: tabId + '-' + name, role: 'tab', 'aria-selected': tab === name,
            'aria-controls': tabId, tabIndex: tab === name ? 0 : -1,
          }))),
        h('div', { role: 'tabpanel', id: tabId, 'aria-labelledby': tabId + '-' + tab },
          tab === 'settings' && h('section', { className: 'ocv-card ocv-stack', 'data-oneclickvirt-settings': true }, h('h2', null, t('settings')), check(t('sidebar'), sidebar, value => { setSidebar(value); saved.sidebar = value; persist(); updateSidebar(value) }), h('p', { className: 'ocv-help' }, t('sidebarHint')), connected && h('p', null, t(status.persistent ? 'persistent' : 'temporary') + ' · ' + status.credentialStore), h('p', { className: 'ocv-help' }, t('hostHint')), h('p', { className: 'ocv-help' }, t('headless')), h('code', null, 'ONE_CLICK_VIRT_API_URL / ONE_CLICK_VIRT_API_TOKEN'), h('p', { className: 'ocv-help' }, t('version') + ' ' + (status?.version || releaseVersion))),
          tab === 'about' && h('section', { className: 'ocv-card ocv-stack', 'data-oneclickvirt-about': true }, h('h2', null, t('aboutProject')), h('p', { className: 'ocv-help' }, t('aboutDescription')), h('h3', null, t('installation')), h('div', { className: 'ocv-row' }, h('a', { href: 'https://www.spiritlhl.net/guide/oneclickvirt/oneclickvirt_install.html', target: '_blank', rel: 'noopener noreferrer' }, t('basicInstallation')), h('a', { href: 'https://www.spiritlhl.net/guide/oneclickvirt/oneclickvirt_advanced_install.html', target: '_blank', rel: 'noopener noreferrer' }, t('advancedInstallation'))), h('h3', null, t('repositories')), h('div', { className: 'ocv-row' }, h('a', { href: 'https://github.com/oneclickvirt/oneclickvirt', target: '_blank', rel: 'noopener noreferrer' }, t('githubRepository')), h('a', { href: 'https://cnb.cool/oneclickvirt/oneclickvirt', target: '_blank', rel: 'noopener noreferrer' }, t('cnbRepository')))),
          !modal && loadError && h('div', { className: 'ocv-error', role: 'alert' }, loadError, ' ', button(t('refresh'), () => setRefreshKey(value => value + 1))),
          !modal && error && h('div', { className: 'ocv-error', role: 'alert' }, error, ' ', button(t('dismiss'), () => setError(''))),
          toast && h('div', { className: 'ocv-toast', role: 'status' }, toast, ' ', button(t('dismiss'), () => setToast(''))),
          pluginUpdate?.latest && h('section', { className: 'ocv-card ocv-stack', role: 'status', 'data-plugin-update': true }, h('h2', null, t('pluginUpdateAvailable')), h('p', { className: 'ocv-help' }, t('pluginUpdateVersions').replace('{current}', packageVersion).replace('{latest}', pluginUpdate.latest)), button(t('openPluginManager'), openUpdate, { className: 'ocv-primary' })),
          pluginUpdate?.error && h('section', { className: 'ocv-card ocv-stack', role: 'status', 'data-plugin-update-error': true }, h('p', { className: 'ocv-help' }, t('pluginUpdateCheckFailed')), button(t('checkPluginUpdateAgain'), () => setPluginUpdateRetry(value => value + 1))),
          tab === 'login' && status?.connectionError && h('p', { className: 'ocv-error' }, t('retryLogin'), ' ', button(t('retry'), () => execute(() => refreshStatus(lifetime.current.signal)))),
          tab === 'login' && status === null && h('p', { className: 'ocv-empty' }, t('loading')),
          tab === 'login' && h('section', { className: 'ocv-card', 'data-oneclickvirt-install-guide': true }, h('h2', null, t('standaloneTitle')), h('p', { className: 'ocv-help' }, t('standaloneHint'))),
          tab === 'login' && h('section', { className: 'ocv-card' }, h('h2', null, t('login')), h('form', { onSubmit: signIn, className: 'ocv-stack' },
            field(t('address'), login.baseUrl, value => setLogin({ ...login, baseUrl: value, captchaId: '', captcha: '' }), { type: 'url', required: true, placeholder: 'https://virt.example.com', autoComplete: 'url' }),
            select(t('loginMode'), login.mode, value => { if (value) setLogin({ ...login, mode: value, password: '', token: '' }) }, [['password', t('passwordLogin')], ['token', t('tokenLogin')]]),
            login.mode === 'password' ? h(React.Fragment, null, field(t('username'), login.username, value => setLogin({ ...login, username: value }), { autoComplete: 'username', required: true }), field(t('password'), login.password, value => setLogin({ ...login, password: value }), { type: 'password', autoComplete: 'current-password', required: true }), h('div', { className: 'ocv-row' }, button(t('captcha'), () => execute(async () => { const value = await api({ action: 'captcha', baseUrl: login.baseUrl, allowHTTP: login.allowHTTP }, lifetime.current.signal); setCaptcha(value.image); setLogin(old => ({ ...old, captchaId: value.captchaId, captcha: '' })) })), captcha && h('img', { src: captcha, alt: t('captcha'), className: 'ocv-captcha' }), field(t('captchaCode'), login.captcha, value => setLogin({ ...login, captcha: value }), { autoComplete: 'off' }))) : field(t('apiToken'), login.token, value => setLogin({ ...login, token: value }), { type: 'password', autoComplete: 'off', required: true }),
            check(t('remember'), login.remember, value => setLogin({ ...login, remember: value })), h('p', { className: 'ocv-help' }, t('rememberHint')), check(t('allowHTTP'), login.allowHTTP, value => setLogin({ ...login, allowHTTP: value })), h('button', { className: 'ocv-primary', type: 'submit', disabled: busy }, t(busy ? 'working' : 'login')))),
          detail && detail.tab === tab && detailView(detail),
          loading && !['login', 'settings', 'about'].includes(tab) && h('small', { role: 'status' }, t('loading')),
          connected && tab === 'overview' && h('section', { className: 'ocv-card' }, h('div', { className: 'ocv-row ocv-between' }, h('h2', null, t('overview')), h('div', { className: 'ocv-row' }, button(t('refresh'), () => setRefreshKey(value => value + 1)), button(t('health'), () => execute(async () => { const revision = epoch.current, data = await call('resource', { uri: 'oneclickvirt://health/status' }); if (revision === epoch.current) setDetail({ tab, data }) })))), h('p', { className: 'ocv-help' }, status.baseUrl), overview ? overviewView(overview) : !loadError && t('loading')),
          connected && tab === 'instances' && h('section', { className: 'ocv-card', 'aria-busy': loading },
            h('div', { className: 'ocv-row ocv-between' }, h('h2', null, t('instances') + ' · ' + instances.total), button(t('create'), () => navigateTo('create'), { className: 'ocv-primary' })),
            h('form', { onSubmit: e => { e.preventDefault(); setPage(1); setRefreshKey(value => value + 1) }, className: 'ocv-row ocv-search' },
              field(t('search'), search, value => { setSearch(value); setPage(1); setDetail(null) }, { placeholder: t('originalName') }),
              select(t('status'), filter, value => { setFilter(value); setPage(1); setDetail(null) }, ['running', 'stopped', 'creating', 'starting', 'stopping', 'restarting', 'error'].map(name => [name, statusLabel(name)])),
              h('button', { type: 'submit', disabled: busy }, t('refresh'))),
            table('instances', [t('name'), t('status'), t('resources'), t('actions')], instances.list.map(row => [
              row.id, identityCell(row), badge(row.status), resources(row),
              h('div', { className: 'ocv-row' }, button(t('details'), () => inspect(row)),
                ...['start', 'stop', 'restart', 'alias', 'delete'].map(action => {
                  const permitted = row[({ start: 'canStart', stop: 'canStop', restart: 'canRestart', delete: 'canDelete' })[action]]
                  const applicable = typeof permitted === 'boolean' ? permitted : action === 'start' ? row.status === 'stopped' : ['restart', 'stop'].includes(action) ? row.status === 'running' : true
                  return button(t(action), () => {
                    setConfirmation(''); setAlias(row.alias || ''); setModal({ action: action === 'alias' ? 'instance_alias' : action + '_instance', row })
                  }, { key: action, className: action === 'delete' ? 'ocv-danger' : '', disabled: busy || !applicable || (action !== 'alias' && row.trafficOperationLocked) })
                }))
            ])), pager(page, setPage, instances.total)),
          connected && tab === 'create' && h('section', { className: 'ocv-card' }, h('h2', null, t('create')), h('p', { className: 'ocv-help' }, t('createHint')), h('form', { onSubmit: review, className: 'ocv-stack' }, h('div', { className: 'ocv-grid' }, select(t('provider'), draft.provider_id, value => updateDraft('provider_id', value), providers.filter(row => supportedTypes(row, admin).length).map(row => [row.id, [row.name || row.id, row.type, row.architecture].filter(Boolean).join(' · ')])), select(t('instanceType'), draft.instance_type, value => { if (value) updateDraft('instance_type', value) }, types.map(type => [type, t(type)]), !selectedProvider)),
            admin && providerTotal > 20 && pager(providerPage, setProviderPage, providerTotal),
            catalogBusy && h('p', null, t('loading')),
            !loading && !providers.some(row => supportedTypes(row, admin).length) && h('p', { className: 'ocv-help' }, t('noNodes')),
            missingSpecs.length > 0 && h('div', { className: 'ocv-note', role: 'status' },
              h('p', null, t('noSpecs').replace('{specs}', missingSpecs.map(specLabel).join(' / '))),
              button(t('overview'), () => navigateTo('overview')), ' ', button(t('retryCatalog'), () => { setError(''); setRefreshKey(value => value + 1) })),
            !loading && draft.provider_id && !allowed && h('p', { className: 'ocv-error' }, t('chooseNode')),
            !catalogBusy && allowed && !catalog && button(t('retryCatalog'), () => { setError(''); setRefreshKey(value => value + 1) }),
            catalog && imageOptions.length === 0 && h('p', { className: 'ocv-help' }, t('noImages')),
            (imageOptions.length > 8 || imageSearch) && field(t('searchImage'), imageSearch, value => { setImageSearch(value); updateDraft('image_id', '') }, { type: 'search' }),
            imageSearch && !filteredImages.length && h('p', { className: 'ocv-help' }, t('noMatchingImage')),
            select(t('image'), draft.image_id, value => updateDraft('image_id', value), filteredImages.map(row => [row.id, (row.displayName || row.name) + ' · ' + row.architecture + (warningKey(row.bootWarning) ? ' · ' + t(warningKey(row.bootWarning) + 'Tag') : '')]), catalogBusy || !catalog),
            warningKey(selectedImage?.bootWarning) && h('p', { className: 'ocv-help', role: 'note' }, t(warningKey(selectedImage.bootWarning) + 'Note')),
            selectedImage && imageRequirements.minimumCpu > 0 && h('p', { className: 'ocv-help', role: 'note', 'data-image-minimum': 'cpu' }, t('imageMinimumCpu').replace('{cpu}', imageRequirements.minimumCpu)),
            selectedImage && imageRequirements.minimumMemoryMB > 0 && h('p', { className: 'ocv-help', role: 'note', 'data-image-minimum': 'memory' }, t('imageMinimumMemory').replace('{memory}', String(imageRequirements.minimumMemoryMB))),
            selectedImage && imageRequirements.minimumDiskMB > 0 && h('p', { className: 'ocv-help', role: 'note', 'data-image-minimum': 'disk' }, t('imageMinimumDisk').replace('{disk}', String(imageRequirements.minimumDiskMB))),
            imageTimeouts.length > 0 && h('p', { className: 'ocv-help', 'data-image-timeouts': true }, t('imageTimeouts') + ' · ' + imageTimeouts.join(' · ')),
            incompleteImage && h('p', { className: 'ocv-error', role: 'alert' }, t('missingMinimums')),
            minimum === null && h('p', { className: 'ocv-help' }, t('noMinimum')),
            selectedImage && !imageRequirements.ready && h('p', { className: 'ocv-error', role: 'alert' }, t('resourceMinimumMismatch')),
            minimum && button(t('applyMinimum'), () => setDraft(old => ({ ...old, ...minimum }))),
            creationFields, select(t('network'), draft.network_type, value => updateDraft('network_type', value), networks.map(value => [value, t('networks.' + value)]), !selectedProvider), h('p', { className: 'ocv-help' }, t('defaultNetwork')), h('button', { type: 'submit', className: 'ocv-primary', disabled: busy || !canCreate || Boolean(loadError) }, t(busy ? 'working' : 'create')))),
          connected && tab === 'providers' && h('section', { className: 'ocv-card' },
            h('div', { className: 'ocv-row ocv-between' }, h('h2', null, t('providers') + ' · ' + providerTotal), button(t('refresh'), () => setRefreshKey(value => value + 1))),
            h('div', { className: 'ocv-row ocv-search' }, field(t('filterNodes'), nodeSearch, setNodeSearch, { type: 'search' })),
            table('providers', [t('provider'), t('status'), t('instanceType'), t('actions')], providers.filter(row => [row.name, row.displayName, row.type, row.architecture, row.region, row.country, row.city].join(' ').toLowerCase().includes(nodeSearch.trim().toLowerCase())).map(row => [
              row.id, stack(button(row.name || row.displayName || t('unknown'), () => setDetail({ tab, id: row.id, kind: 'provider', data: row }), { className: 'ocv-link' }), h('small', null, ['#' + row.id, row.type || row.providerType, row.architecture, row.region].filter(Boolean).join(' · '))),
              stack(badge(row.status || row.healthStatus), row.healthStatus && h('small', null, statusLabel(row.healthStatus))),
              supportedTypes(row, admin).map(key => t(key)).join(' / ') || '—',
              h('div', { className: 'ocv-row' }, button(t('details'), () => setDetail({ tab, id: row.id, kind: 'provider', data: row })),
                button(t('create'), () => { updateDraft('provider_id', String(row.id)); navigateTo('create') }, { disabled: busy || !supportedTypes(row, admin).length }),
                admin && button(t('health'), () => execute(async () => { const data = await call('health_check', { provider_id: row.id }); setDetail({ tab, id: row.id, data }) })),
                admin && button(t('metrics'), () => execute(async () => { const data = await call('get_metrics', { provider_id: row.id }); setDetail({ tab, id: row.id, kind: 'metrics', data }) })))
            ])), admin && pager(providerPage, setProviderPage, providerTotal)),
          connected && tab === 'tasks' && h('section', { className: 'ocv-card' },
            h('div', { className: 'ocv-row ocv-between' }, h('h2', null, t('tasks') + ' · ' + tasks.total),
              select(t('status'), taskStatus, value => { setTaskStatus(value); setTaskPage(1); setDetail(null) },
                ['pending', 'running', 'processing', 'completed', 'failed', 'cancelling', 'cancelled'].map(key => [key, statusLabel(key)])),
              button(t('refresh'), () => setRefreshKey(value => value + 1))),
            h('p', { className: 'ocv-help' }, t('taskHint')), taskTable(tasks.list), pager(taskPage, setTaskPage, tasks.total)),
        )),
        modal && h('div', { className: 'ocv-modal-backdrop' }, h('section', { className: 'ocv-modal', role: 'dialog', 'aria-modal': true, 'aria-label': t('confirm') }, h('h2', null, t('confirm')), h('p', null, (modal.action === 'cancel_task' ? [taskName(modal.row), modal.row.instanceName || modal.row.providerName].filter(Boolean).join(' · ') : display(modal.row) + (modal.row.alias ? ' · ' + original(modal.row) : '')) + ' (#' + modal.row.id + ')'), modal.action === 'create_instance' ? reviewCreation() : modal.action === 'create_snapshot' ? stack(
          field(t('snapshotName'), snapshotName, setSnapshotName, { maxLength: 128, autoFocus: true, autoComplete: 'off' }),
          h('p', { className: 'ocv-help' }, t('snapshotHint'))) : modal.action === 'instance_alias' ? h(React.Fragment, null, field(t('alias'), alias, setAlias, { maxLength: 128, autoFocus: true }), h('p', { className: 'ocv-help' }, t('aliasHint'))) : modal.action === 'delete_instance' ? h(React.Fragment, null, h('p', { className: 'ocv-danger' }, t('deleteHint')), field(t('originalName'), confirmation, setConfirmation, { autoFocus: true, autoComplete: 'off' })) : modal.action === 'remote_workspace' ? stack(
            !modal.native && check(t('usePassword'), savePassword, setSavePassword),
            field(t('remotePath'), remotePath, setRemotePath, { autoComplete: 'off', maxLength: 1024, autoFocus: true, disabled: busy || Boolean(modal.trust) }),
            h('p', { className: 'ocv-help' }, t(modal.native ? 'nativeHint' : 'remoteWorkspaceWarning')),
            h('p', { className: 'ocv-help' }, t('remotePathHint')),
            modal.trust && h('div', { className: 'ocv-note', role: 'alert' },
              h('strong', null, t('verifyHost')),
              h('code', null, modal.trust.username + '@' + modal.trust.host + ' · ' + modal.trust.port),
              ...modal.trust.keys.map(key => h('code', { key: key.fingerprint }, key.type + ' ' + key.fingerprint)),
              h('p', null, t('verifyHint')))) : h('p', null, t(({ register_exec_host: 'execHint', unregister_exec_host: 'removeExecHint', cancel_task: 'cancelTask' })[modal.action] || modal.action.split('_')[0])), error && h('div', { className: 'ocv-error', role: 'alert' }, error), h('div', { className: 'ocv-actions' }, button(modal.trust ? t('trustAction') : modal.action === 'remote_workspace' ? t('createRemoteWorkspace') : t('confirm'), modal.action === 'create_instance' ? create : modal.action === 'remote_workspace' ? prepareRemoteWorkspace : doMutation, { className: modal.action === 'delete_instance' ? 'ocv-danger' : 'ocv-primary', disabled: busy || (modal.action === 'create_snapshot' && !snapshotName.trim()) || (modal.action === 'delete_instance' && confirmation !== original(modal.row)) || (modal.action === 'remote_workspace' && !remotePath.trim()) }), button(t('cancel'), () => { setError(''); setModal(null) })))),
        consoleDialog)
    }
    // Native tool rows are also mounted in chats when the management panel
    // has never been opened. Keep the view independent of the panel's CSS.
    // Previous DSH releases can replay serialized tool results. Only display
    // known fields, even when a historical record predates server redaction.
    const safeSummary = value => String(value).slice(0, 32000)
      .replace(/(\/console\/web\/)[^/?#\s]+/gi, '$1[redacted]')
      .replace(/((?:password|passwd|token|api[_-]?key|authorization|cookie|secret)\s*["']?\s*[:=]\s*["']?(?:Bearer\s+)?)[^\s,"'&}]+/gi, '$1[redacted]')
    const toolLines = (block, t, operation) => {
      const lines = []
      const localized = (group, key) => Object.hasOwn(dictionaries.en[group], key) ? t(group + '.' + key) : key
      const valueText = (key, value) => {
        if (typeof value === 'boolean') return t(value ? 'yes' : 'no')
        if (key === 'status' || key === 'healthStatus') return localized('statuses', value)
        if (key === 'taskType') return localized('taskNames', value)
        if (key === 'instanceType' && ['vm', 'container'].includes(value)) return t(value)
        if (key === 'networkType') return localized('networks', value)
        if (['progress', 'cpuUsage', 'memoryUsage', 'diskUsage'].includes(key)) return value + '%'
        return safeSummary(value).slice(0, 240)
      }
      const row = (data, depth = 0) => {
        if (depth > 4 || !data || typeof data !== 'object' || lines.length > 32) return
        if (Array.isArray(data)) {
          for (const item of data.slice(0, 20)) row(item, depth + 1)
          if (data.length > 20) lines.push(t('toolsMore'))
          if (!data.length) lines.push(t('empty'))
          return
        }
        const parts = []
        for (const [key, value] of Object.entries(data)) {
          if (!Object.hasOwn(dictionaries.en.fields, key) || value == null || value === '' || value === '[redacted]' || typeof value === 'object') continue
          if (typeof value === 'string' && /^[\[{]/.test(value.trim())) continue
          const text = valueText(key, value)
          parts.push(key === 'id' ? '#' + text : t('fields.' + key) + ' ' + text)
        }
        if (parts.length) lines.push(parts.join(' · '))
        for (const key of ['data', 'value', 'result', 'list', 'statistics', 'instances', 'systemStatus', 'resourceUsage', 'recentInstances', 'images', 'tasks', 'instance', 'metrics']) {
          if (data[key]) row(data[key], depth + 1)
        }
      }
      const fieldLabels = new Map(Object.keys(dictionaries.en.fields).map(key =>
        [key.replace(/([a-z])([A-Z])/g, '$1 $2').replaceAll('_', ' ').toLowerCase(), t('fields.' + key)]))
      const translated = line => {
        if (line === 'Request accepted. Check tasks and instance status for completion.') return t('submitted')
        if (line === 'No data returned.') return t('empty')
        if (operation === 'instance_alias' && /^Display alias saved for instance #\d+\.$/.test(line)) return t('saved') + ' · ' + line.match(/#\d+/)[0]
        if (operation === 'register_exec_host') {
          const host = /^Registered (.+)\. Select the host in DSH, verify its fingerprint and wait for the connection before running tools\. Current chat unchanged\.$/.exec(line)
          if (host) return host[1] + ' · ' + t('execRegisteredChat')
        }
        if (operation === 'unregister_exec_host' && /^Disconnected execution host for instance #\d+\.$/.test(line)) return t('execRemoved') + ' · ' + line.match(/#\d+/)[0]
        if (operation === 'prepare_remote_workspace') {
          if (line.startsWith('SSH directory verified for instance #')) return t('verifiedSSH') + ' · ' + line.split(' ').at(-1)
          if (line.startsWith('Open it from the DSH workspace list')) return t('remoteWorkspaceReady')
          if (line.startsWith('Workspace registration was not confirmed.')) return t('remoteMirrorReady')
          if (line.startsWith('Native execution host: ')) return t(line.endsWith(': full') ? 'sandboxFull' : 'sandboxLimited')
          if (line.startsWith('The current chat session ') || line.startsWith('Restricted commands are unavailable ')) return ''
        }
        return line.replace(/^(• )?([a-zA-Z ]+): (.+)$/, (_, prefix, key, value) =>
          (prefix || '') + (fieldLabels.get(key.toLowerCase()) || key) + ' · ' + localized('statuses', value))
          .split(' · ').map((part, i) => {
            if (i === 0) return part
            if (part === 'vm' || part === 'container') return t(part)
            if (part === 'can cancel') return t('mayCancel')
            if (/^instance #\d+$/.test(part)) return t('instances') + ' ' + part.split(' ')[1]
            if (Object.hasOwn(dictionaries.en.taskNames, part)) return t('taskNames.' + part)
            if (Object.hasOwn(dictionaries.en.networks, part)) return t('networks.' + part)
            return localized('statuses', part)
          }).join(' · ')
      }
      for (const part of Array.isArray(block?.content) ? block.content : []) {
        if (part?.type === 'json') { row(part.json ?? part.data ?? part.value); continue }
        if (part?.type !== 'text' || typeof part.text !== 'string') continue
        const text = part.text.trim().replace(/^`{3}(?:json)?\s*([\s\S]*?)\s*`{3}$/i, '$1')
        if (/^[\[{]/.test(text)) {
          if (text.length <= 512000) { try { row(JSON.parse(text)) } catch {} }
          continue
        }
        const headings = { Instances: 'instances', Nodes: 'providers', Tasks: 'tasks', Images: 'image', 'Port mappings': 'ports', Snapshots: 'snapshots' }
        for (const line of safeSummary(text).split('\n')) {
          if (/^\s*[\[{]/.test(line) || /:\s*[\[{]["{]/.test(line)) continue
          lines.push(translated(line.replace(/^(Instances|Nodes|Tasks|Images|Port mappings|Snapshots): /, (_, title) => t(headings[title]) + ' · ')
            .replace(/step\.(\w+)(?::([^\n]*))?/g, (_, key, param) => localized('steps', key).replace(/\{(?:n|name)\}/g, () => param || ''))))
        }
      }
      if (!lines.length && Object.hasOwn(dictionaries.en.errors, block?.error?.code)) lines.push(t('errors.' + block.error.code))
      return lines.filter(Boolean).slice(0, 40)
    }
    function ToolCard({ toolName, block, phase, t, useDisclosure, open }) {
      const [local, setLocal] = React.useState(false)
      const disclosure = useDisclosure?.()
      const expanded = disclosure?.expanded ?? local
      const name = toolName.replace(/^oneclickvirt_/, '')
      const state = phase !== 'result' ? 'running' : block?.isError ? 'failed' : 'completed'
      const lines = phase === 'result' ? toolLines(block, t, name) : []
      let args = {}
      try { args = JSON.parse(block?.call?.argsRaw || '{}') || {} } catch {}
      const section = ['catalog', 'list_images'].includes(name) ? 'create' :
        ['list_providers', 'health_check'].includes(name) || name === 'get_metrics' && args.provider_id || args.uri === 'oneclickvirt://providers/list' ? 'providers' :
        ['tasks', 'cancel_task', 'get_task_detail', 'create_instance', 'create_snapshot', 'start_instance', 'stop_instance', 'restart_instance', 'delete_instance'].includes(name) ? 'tasks' :
        ['guide', 'get_system_status'].includes(name) || name === 'resource' && args.uri !== 'oneclickvirt://instances/list' || name === 'get_metrics' && !args.instance_id ? 'overview' : 'instances'
      const id = React.useId()
      const control = { color: 'inherit', background: 'none', cursor: 'pointer', border: 0, padding: '4px 0', font: 'inherit', textAlign: 'start' }
      return h('section', { 'data-oneclickvirt-tool': name, style: { fontSize: 13, lineHeight: 1.6, padding: '6px 0', overflowWrap: 'anywhere' } },
        h('button', { type: 'button', style: control, 'aria-expanded': expanded, 'aria-controls': id,
          onClick: () => (disclosure?.setExpanded || setLocal)(!expanded) }, expanded ? '▾ ' : '▸ ', 'OneClickVirt · ', t('tools.' + name), ' · ', t('statuses.' + state)),
        !expanded && lines.length > 0 && h('div', { style: { color: 'var(--dsw-alias-label-secondary,inherit)', textOverflow: 'ellipsis', whiteSpace: 'nowrap', overflow: 'hidden' } }, lines[0]),
        h('div', { id, hidden: !expanded }, h('div', { style: { whiteSpace: 'pre-wrap', maxHeight: 320, overflow: 'auto' } },
          lines.length ? lines.map((line, i) => h('div', { key: i, style: { paddingBlock: 2 } }, line))
            : phase === 'result' ? t('toolUnavailable') : t('statuses.running')),
          h('button', { type: 'button', style: { ...control, color: 'var(--dsw-alias-label-link,#426be5)' }, onClick: () => open(section, args.instance_id) }, t('openPlugin') + ' · ' + t(section) + (section === 'instances' && Number.isSafeInteger(args.instance_id) ? ' #' + args.instance_id : ''))))
    }
    return { inject: ['slots', 'locale', 'layout'], apply(ctx) {
      disposed = false
      ctx.effect(() => ctx.locale.register('oneclickvirt', Object.fromEntries(Object.entries(dictionaries).map(([lang, values]) => [lang, Object.fromEntries(Object.entries(values).flatMap(([key, value]) => typeof value === 'string' ? [[key, value]] : Object.entries(value).map(([name, text]) => [key + '.' + name, text])))]))))
      const t = ctx.locale.bind('oneclickvirt')
      const navigation = ctx.get?.('pluginNavigation')
      const openUpdate = () => {
        if (typeof navigation?.openBundle === 'function') navigation.openBundle('dsh-plugin-oneclickvirt')
        else window.open('https://www.npmjs.com/package/dsh-plugin-oneclickvirt', '_blank', 'noopener,noreferrer')
      }
      const openExtension = () => {
        const bundle = '@deepseek-ai/dsh-client-ui-exec-host'
        if (typeof navigation?.openBundle === 'function') navigation.openBundle(bundle)
        else window.open('https://www.npmjs.com/package/' + bundle, '_blank', 'noopener,noreferrer')
      }
      const open = (section, instanceId) => {
        pendingInstance = section === 'instances' && Number.isSafeInteger(instanceId) && instanceId > 0 ? instanceId : null
        saved.tab = section; persist()
        ctx.layout.selectPanel('oneclickvirt')
        window.dispatchEvent(new window.CustomEvent('oneclickvirt:open', { detail: section }))
      }
      ctx.slots.inject('tool.call.toolview', () => {
        const dispose = Object.keys(dictionaries.en.tools).map(name => ctx.slots.register(
          { name: 'tool.call.toolview', key: 'oneclickvirt_' + name, locale: 'oneclickvirt' },
          props => h(ToolCard, { ...props, open })))
        return () => dispose.forEach(fn => { if (typeof fn === 'function') fn() })
      })
      let sidebarDispose = null, showing = null
      updateSidebar = show => {
        if (disposed || show === showing) return
        showing = show
        if (typeof sidebarDispose === 'function') sidebarDispose()
        sidebarDispose = show ? ctx.slots.inject('sidebar.panellist', () => ctx.slots.register({ name: 'sidebar.panellist', id: 'oneclickvirt', order: 26, label: () => t('panel'), locale: 'oneclickvirt' }, Icon)) : null
      }
      ctx.slots.inject('main', () => ctx.slots.register({ name: 'main', key: 'oneclickvirt', locale: 'oneclickvirt' }, Seat))
      ctx.slots.inject('shell.overlay', () => ctx.slots.register({ name: 'shell.overlay', id: 'oneclickvirt-keeper', locale: 'oneclickvirt' }, ({ t }) => h(Keeper, { t, openUpdate, openExtension })))
      ctx.slots.inject('sidebar.panellist.actions', () => ctx.slots.register({ name: 'sidebar.panellist.actions', id: 'oneclickvirt-open', order: 81 }, ({ onDismiss }) => h('button', { type: 'button', className: 'ocv-menu', onClick: () => { ctx.layout.selectPanel('oneclickvirt'); onDismiss?.() } }, t('restore'))))
      updateSidebar(saved.sidebar)
      ctx.effect(() => () => { disposed = true; updateSidebar = () => {}; if (typeof sidebarDispose === 'function') sidebarDispose() })
    } }
  },
})
