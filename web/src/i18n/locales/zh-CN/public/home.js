export default {
  title: 'OneClickVirt',
  nav: {
    login: '登录',
    register: '注册'
  },
  hero: {
    title: '开源虚拟化管理平台',
    description: 'OneClickVirt 提供开源简单易用的虚拟机和容器管理，支持多种虚拟化开设。',
    loginButton: '帐户登录',
    registerButton: '注册使用'
  },
  features: {
    vm: {
      title: '虚拟机管理',
      description: '快速创建和管理虚拟机实例'
    },
    container: {
      title: '容器管理',
      description: '快速创建和管理容器实例'
    },
    monitoring: {
      title: '监控面板',
      description: '实时监控资源使用情况'
    }
  },
  platformOverview: {
    title: '平台概览',
    description: '当前平台运行状态'
  },
  platforms: {
    title: '支持的虚拟化平台',
    description: '一键对接多种主流虚拟化技术，点击卡片查看对应开源项目'
  },
  stats: {
    users: '用户数量',
    nodes: '节点数量',
    containers: '容器数量',
    vms: '虚拟机数量'
  },
  announcements: {
    title: '系统公告',
    typeHomepage: '首页公告',
    typeTopbar: '顶部栏公告'
  },
  supporters: {
    title: '赞助方',
    description: '感谢以下团体或个人赞助 OneClickVirt 项目'
  },
  footer: {
    coreProjects: '核心项目',
    relatedProjects: '相关项目',
    moreProjects: '更多项目',
    supportAndDocs: '支持',
    supporters: '赞助方',
    documentation: '使用文档',
    feedback: '问题反馈',
    communityGroup: '交流群组',
    allRightsReserved: 'All rights reserved.',
    openSourceProject: '一键虚拟化旗下开源项目',
    serverVersion: '主控版本',
    latestVersion: '最新版本',
    versionFetchFailed: '版本获取失败，后端可能已断连',
    manageUpdates: '升级管理',
    updateDialogTitle: '主控版本管理',
    currentVersion: '当前版本',
    deploymentMode: '部署模式',
    deploymentFlavor: '发布类型',
    updateTab: '升级',
    rollbackTab: '回退',
    commandsTab: '命令',
    selectVersion: '选择目标版本',
    deploymentReasons: {
      docker: '请在“命令”页拉取镜像，再按原配置和挂载卷重建容器。',
      compose: '请使用“命令”页中的 Docker Compose 命令构建并重建 API 和 Web 服务。',
      source: '请在源码目录完成构建和数据库迁移，可在“命令”页复制构建命令。',
      embedded: '未检测到受控的 systemd 服务，请沿用原镜像或软件包升级。',
      disabled: '管理员已通过 ONECLICKVIRT_UPDATE_ENABLED=false 禁用面板更新。',
      unknown: '无法识别部署方式，面板不会修改宿主机或提供安装命令。'
    },
    manualCommands: {
      'script-upgrade': {
        label: '使用原安装脚本升级',
        description: '仅适用于受控的 systemd 安装。安装器会备份当前版本，并在升级失败时执行恢复流程。'
      },
      'script-rollback': {
        label: '使用原安装脚本回退到指定版本',
        description: '仅适用于受控的 systemd 安装。回退只替换主控和 Web 文件，数据库迁移不会自动撤销。'
      },
      restart: {
        label: '重启主控并重载已配置的反向代理',
        description: '仅重启受控的 systemd 服务并重载 ONECLICKVIRT_PROXY_SERVICES 中指定的反向代理。'
      },
      'docker-list': {
        label: '查看容器名称和镜像',
        description: '请确认容器名和当前镜像类型，区分内置数据库版和 no-db 版。'
      },
      'docker-inspect': {
        label: '导出容器配置',
        description: '若容器名不是 oneclickvirt，请先替换。导出的文件包含环境变量、端口、网络和挂载信息，请妥善保管。'
      },
      'docker-pull-full': {
        label: '拉取内置数据库版镜像',
        description: '使用 GHCR 时，请将 Docker Hub 镜像名改为 ghcr.io/oneclickvirt/oneclickvirt。拉取后，务必按原数据卷、环境变量和端口配置重建容器。'
      },
      'docker-pull-no-db': {
        label: '拉取 no-db 版镜像',
        description: '使用 GHCR 时，请将 Docker Hub 镜像名改为 ghcr.io/oneclickvirt/oneclickvirt。拉取后，务必按原外部数据库配置、存储卷、环境变量和端口重建容器。'
      },
      compose: {
        label: '使用 Compose 构建并重建 API 和 Web 服务',
        description: '请在包含 docker-compose.yaml 的仓库目录执行。命令切换到所选版本，仅重建 api 和 web，保留 mysql_data 数据卷。'
      },
      source: {
        label: '从源码构建主控和前端',
        description: '请在仓库根目录执行。构建完成后，仍需按原进程管理方式部署产物并重启服务。'
      }
    },
    manualCommandVersion: '手动命令目标版本',
    manualCommandVersionHint: '选择要拉取或构建的发布版本。Docker 拉取后仍需按原配置重建容器。',
    selectRollbackVersion: '选择回退版本或本地备份',
    assetUnavailable: '资产不可用',
    localBackup: '本地备份',
    updateNow: '立即升级',
    rollbackNow: '立即回退',
    restartNow: '重启主控',
    noCommands: '当前部署没有可展示的命令',
    destructiveCommand: '会修改运行环境',
    copyCommand: '复制命令',
    updateLoadFailed: '获取升级信息失败',
    operationRunning: '操作进行中',
    reconnecting: '主控正在重启，等待连接恢复',
    operationSubmitted: '操作已提交',
    operationFailed: '操作失败',
    updateConfirm: '确定升级到 {version} 吗？升级会备份当前主控和 Web 文件，并重启服务。',
    rollbackConfirm: '确定回退到 {version} 吗？数据库迁移不会自动逆向回退。',
    restartConfirm: '确定重启主控服务吗？当前页面会短暂断开。',
    rollbackWarning: '回退只替换主控和 Web 资产；数据库迁移通常保持向前兼容，请先确认版本兼容性。',
    rollbackDatabaseNote: '数据库迁移通常不会自动逆向回退，请在生产操作前保留数据库备份。'
  },
  errors: {
    fetchAnnouncementsFailed: '获取公告失败:',
    checkInitFailed: '检查系统初始化状态失败:'
  },
  debug: {
    checkingInit: '首页检查初始化状态:',
    needInitRedirect: '系统需要初始化，跳转到初始化页面',
    serverConnectionFailed: '服务器连接失败，可能需要初始化，跳转到初始化页面'
  }
}
