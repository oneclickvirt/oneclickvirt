export default {
  title: 'OneClickVirt',
  nav: {
    login: 'Login',
    register: 'Register'
  },
  hero: {
    title: 'Open Source Virtualization Management Platform',
    description: 'OneClickVirt provides an easy-to-use open-source virtual machine and container management platform, supporting multiple virtualization technologies.',
    loginButton: 'Account Login',
    registerButton: 'Register Now'
  },
  features: {
    vm: {
      title: 'Virtual Machine Management',
      description: 'Quickly create and manage virtual machine instances'
    },
    container: {
      title: 'Container Management',
      description: 'Quickly create and manage container instances'
    },
    monitoring: {
      title: 'Monitoring Dashboard',
      description: 'Real-time resource usage monitoring'
    }
  },
  platformOverview: {
    title: 'Platform Overview',
    description: 'Real-time platform operational statistics'
  },
  platforms: {
    title: 'Supported Virtualization Platforms',
    description: 'One-click integration with multiple mainstream virtualization technologies. Click a card to view the open-source project'
  },
  stats: {
    users: 'Users',
    nodes: 'Nodes',
    containers: 'Containers',
    vms: 'Virtual Machines'
  },
  announcements: {
    title: 'System Announcements',
    typeHomepage: 'Homepage Announcement',
    typeTopbar: 'Top Bar Announcement'
  },
  supporters: {
    title: 'Sponsors',
    description: 'Thanks to these groups and individuals for sponsoring OneClickVirt'
  },
  footer: {
    coreProjects: 'Core Projects',
    relatedProjects: 'Related Projects',
    moreProjects: 'More Projects',
    supportAndDocs: 'Support',
    supporters: 'Sponsors',
    documentation: 'Documentation',
    feedback: 'Issue Feedback',
    communityGroup: 'Community Group',
    allRightsReserved: 'All rights reserved.',
    openSourceProject: 'Open Source Projects by OneClickVirt',
    serverVersion: 'Server',
    latestVersion: 'Latest',
    versionFetchFailed: 'Version unavailable, backend may be disconnected',
    manageUpdates: 'Manage updates',
    updateDialogTitle: 'Controller version management',
    currentVersion: 'Current version',
    deploymentMode: 'Deployment mode',
    deploymentFlavor: 'Release flavor',
    updateTab: 'Update',
    rollbackTab: 'Rollback',
    commandsTab: 'Commands',
    selectVersion: 'Select target version',
    deploymentReasons: {
      docker: 'Use the Commands tab to pull the image, then recreate the container with its original settings and volumes.',
      compose: 'Use the Commands tab to rebuild and recreate the API and web services with Docker Compose.',
      source: 'Build the release and run migrations from your source directory. The Commands tab provides the build command.',
      embedded: 'This installation has no managed systemd service. Update it using the original image or package.',
      disabled: 'The administrator disabled panel updates with ONECLICKVIRT_UPDATE_ENABLED=false.',
      unknown: 'The deployment type is unknown. Host changes and installer commands are unavailable.'
    },
    manualCommands: {
      'script-upgrade': {
        label: 'Upgrade with the original installer',
        description: 'For managed systemd installations only. The installer backs up the current version and handles recovery if the upgrade fails.'
      },
      'script-rollback': {
        label: 'Roll back with the original installer',
        description: 'For managed systemd installations only. Rollback replaces the controller and web files. It does not reverse database migrations.'
      },
      restart: {
        label: 'Restart the controller and reload configured proxies',
        description: 'Restarts the managed systemd service and reloads only the reverse proxies listed in ONECLICKVIRT_PROXY_SERVICES.'
      },
      'docker-list': {
        label: 'List container names and images',
        description: 'Check the container name and whether the image uses a built-in database or the no-db variant.'
      },
      'docker-inspect': {
        label: 'Save the container configuration',
        description: 'Replace oneclickvirt with your container name if different. Keep this file private. It includes environment variables, ports, networks and mounts.'
      },
      'docker-pull-full': {
        label: 'Pull the image with a built-in database',
        description: 'For GHCR, use ghcr.io/oneclickvirt/oneclickvirt in place of the Docker Hub image name. After pulling, recreate the container with the original data volumes, environment and ports.'
      },
      'docker-pull-no-db': {
        label: 'Pull the no-db image',
        description: 'For GHCR, use ghcr.io/oneclickvirt/oneclickvirt in place of the Docker Hub image name. After pulling, recreate the container with the original external database settings, storage volume, environment and ports.'
      },
      compose: {
        label: 'Rebuild the API and web services with Compose',
        description: 'Run this in the repository directory containing docker-compose.yaml. It checks out the selected release and recreates only api and web, preserving the mysql_data volume.'
      },
      source: {
        label: 'Build the controller and frontend from source',
        description: 'Run this from the repository root. Deploy the build output and restart the services using your existing process manager.'
      }
    },
    manualCommandVersion: 'Manual command target version',
    manualCommandVersionHint: 'Choose the release to pull or build. After pulling a Docker image, recreate the container with its original configuration.',
    selectRollbackVersion: 'Select a rollback release or local backup',
    assetUnavailable: 'Assets unavailable',
    localBackup: 'Local backup',
    updateNow: 'Update now',
    rollbackNow: 'Rollback now',
    restartNow: 'Restart controller',
    noCommands: 'No manual commands are available for this deployment',
    destructiveCommand: 'Changes runtime files',
    copyCommand: 'Copy command',
    updateLoadFailed: 'Failed to load update information',
    operationRunning: 'Operation in progress',
    reconnecting: 'Controller is restarting; waiting for the connection',
    operationSubmitted: 'Operation submitted',
    operationFailed: 'Operation failed',
    updateConfirm: 'Update to {version}? The current controller and Web files will be backed up and the service restarted.',
    rollbackConfirm: 'Rollback to {version}? Database migrations are not automatically reversed.',
    restartConfirm: 'Restart the controller service? This page will disconnect briefly.',
    rollbackWarning: 'Rollback replaces controller and Web assets only. Database migrations are normally forward-compatible; verify compatibility first.',
    rollbackDatabaseNote: 'Database migrations are not automatically reversed. Keep a database backup before production operations.'
  },
  errors: {
    fetchAnnouncementsFailed: 'Failed to fetch announcements:',
    checkInitFailed: 'Failed to check system initialization status:'
  },
  debug: {
    checkingInit: 'Checking initialization status on homepage:',
    needInitRedirect: 'System needs initialization, redirecting to init page',
    serverConnectionFailed: 'Server connection failed, may need initialization, redirecting to init page'
  }
}
