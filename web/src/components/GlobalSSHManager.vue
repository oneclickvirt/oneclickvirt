<template>
  <Teleport to="body">
    <!-- 所有SSH终端连接（包括显示和最小化的） -->
    <div 
      v-for="conn in allConnections" 
      :key="conn.connectionKey"
    >
      <!-- SSH对话框 -->
      <el-dialog
        v-model="conn.visible"
        :title="t('user.instanceDetail.sshTerminalTitle', { name: conn.instanceName })"
        width="80%"
        top="5vh"
        :before-close="() => closeConnection(conn.connectionKey)"
        :destroy-on-close="false"
        :append-to-body="true"
        :close-on-click-modal="false"
        :fullscreen="conn.viewMode === 'browser'"
        :close-on-press-escape="conn.viewMode === 'normal'"
        class="ssh-terminal-dialog console-view-dialog"
      >
        <template #header>
          <div class="ssh-dialog-header">
            <RemoteTerminalToolbar
              :title="t('user.instanceDetail.sshTerminalTitle', { name: conn.instanceName })"
              :active-view="conn.activeView || 'terminal'"
              :supports-sftp="conn.mode !== 'exec'"
              :show-view-switch="conn.mode !== 'exec'"
              :actions="getToolbarActions(conn)"
              @update:active-view="(view) => setConnectionView(conn.connectionKey, view)"
              @action="(action) => handleToolbarAction(action, conn)"
            />
            <ConsoleViewModes
              v-model="sshStore.connections[conn.connectionKey].viewMode"
              :visible="conn.visible"
            />
          </div>
        </template>
        <div class="ssh-dialog-content">
          <div
            v-show="conn.mode === 'exec' || (conn.activeView || 'terminal') === 'terminal'"
            class="terminal-panel"
          >
            <SSHTerminal
              :ref="el => setTerminalRef(conn.connectionKey, el)"
              :instance-id="conn.instanceId"
              :fullscreen="conn.viewMode === 'screen'"
              :instance-name="conn.instanceName"
              :is-admin="conn.isAdmin || false"
              :mode="conn.mode || 'ssh'"
              :share-token="conn.shareToken || ''"
              @close="() => closeConnection(conn.connectionKey)"
              @error="(error) => handleSSHError(conn.connectionKey, error)"
            />
          </div>

          <div
            v-if="conn.mode !== 'exec' && (conn.activeView || 'terminal') === 'sftp'"
            class="sftp-panel"
          >
            <SFTPPanel
              :ref="el => setSftpRef(conn.connectionKey, el)"
              :entity-type="conn.shareToken ? 'share-instance' : (conn.isAdmin ? 'admin-instance' : 'user-instance')"
              :entity-id="conn.shareToken || conn.instanceId"
              :active="(conn.activeView || 'terminal') === 'sftp'"
            />
          </div>
        </div>
      </el-dialog>
    </div>

    <!-- 所有最小化的SSH连接悬浮窗 -->
    <div 
      v-for="(conn, index) in minimizedConnections" 
      :key="`min-${conn.connectionKey}`"
      class="ssh-minimized-container"
      :style="{ bottom: `${20 + index * 60}px` }"
    >
      <div
        class="ssh-minimized-header"
        @click="restoreConnection(conn.connectionKey)"
      >
        <span>{{ t('user.instanceDetail.sshTerminalTitle', { name: conn.instanceName }) }}</span>
        <el-button 
          :icon="Close"
          text
          size="small" 
          class="close-btn"
          @click.stop="closeConnection(conn.connectionKey)"
        />
      </div>
    </div>
  </Teleport>
</template>

<script setup>
import { computed, ref } from 'vue'
import { Close, Minus, Refresh, FullScreen } from '@element-plus/icons-vue'
import { useSSHStore } from '@/pinia/modules/ssh'
import { ElMessage } from 'element-plus'
import { useI18n } from 'vue-i18n'
import SSHTerminal from '@/components/SSHTerminal.vue'
import SFTPPanel from '@/components/SFTPPanel.vue'
import ConsoleViewModes from '@/components/ConsoleViewModes.vue'
import RemoteTerminalToolbar from '@/components/RemoteTerminalToolbar.vue'

const { t } = useI18n()

const sshStore = useSSHStore()

// 存储所有终端组件的引用
const terminalRefs = ref({})
const sftpRefs = ref({})

const allConnections = computed(() => {
  return Object.entries(sshStore.connections).map(([connectionKey, conn]) => ({
    connectionKey,
    ...conn
  }))
})

const minimizedConnections = computed(() => sshStore.minimizedConnections)

const setTerminalRef = (instanceId, el) => {
  if (el) {
    terminalRefs.value[instanceId] = el
  } else {
    delete terminalRefs.value[instanceId]
  }
}

const setSftpRef = (instanceId, el) => {
  if (el) {
    sftpRefs.value[instanceId] = el
  } else {
    delete sftpRefs.value[instanceId]
  }
}

const setConnectionView = (connectionKey, view) => {
  sshStore.setActiveView(connectionKey, view)
}

const restoreConnection = (instanceId) => {
  sshStore.showConnection(instanceId)
}

const minimizeConnection = (instanceId) => {
  sshStore.minimizeConnection(instanceId)
}

const closeConnection = (instanceId) => {
  // 清理终端连接
  const terminal = terminalRefs.value[instanceId]
  if (terminal && terminal.cleanup) {
    terminal.cleanup()
  }
  delete terminalRefs.value[instanceId]
  delete sftpRefs.value[instanceId]
  sshStore.closeConnection(instanceId)
}

const reconnectSSH = async (instanceId) => {
  const terminal = terminalRefs.value[instanceId]
  const sftpPanel = sftpRefs.value[instanceId]

  if (terminal && terminal.reconnect) {
    terminal.reconnect()
  } else {
    ElMessage.warning(t('user.instanceDetail.sshTerminalNotReady'))
    return
  }

  if (sftpPanel && sftpPanel.refreshNow) {
    try {
      await sftpPanel.refreshNow(true)
    } catch (error) {
      console.warn('SFTP refresh after reconnect failed:', error)
    }
  }
}

const getToolbarActions = (conn) => {
  const actions = [
    {
      key: 'minimize',
      label: t('user.instanceDetail.sshMinimize'),
      title: t('user.instanceDetail.sshMinimize'),
      icon: Minus
    },
    {
      key: 'reconnect',
      label: t('user.instanceDetail.sshReconnect'),
      title: t('user.instanceDetail.sshReconnect'),
      icon: Refresh
    }
  ]

  if (conn.mode !== 'exec') {
    actions.push({
      key: 'newWindow',
      label: t('user.instanceDetail.sshNewWindow'),
      title: t('user.instanceDetail.sshOpenInNewWindow'),
      icon: FullScreen
    })
  }

  return actions
}

const handleToolbarAction = (action, conn) => {
  if (action === 'minimize') {
    minimizeConnection(conn.connectionKey)
    return
  }
  if (action === 'reconnect') {
    reconnectSSH(conn.connectionKey)
    return
  }
  if (action === 'newWindow') {
    openSSHInNewWindow(conn)
  }
}

const handleSSHError = (instanceId, error) => {
  console.error(`SSH连接错误 (${instanceId}):`, error)
  ElMessage.error(t('user.instanceDetail.sshConnectFailed'))
}

const openSSHInNewWindow = (conn) => {
  const token = conn.shareToken ? '' : sessionStorage.getItem('token')
  
  if (!conn.shareToken && !token) {
    ElMessage.error(t('errors.unauthorized'))
    return
  }
  
  // 构建WebSocket URL
  const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  let wsHost = window.location.host
  
  // 开发环境处理
  if (import.meta.env.MODE === 'development' && import.meta.env.VITE_SERVER_PORT) {
    const serverPort = import.meta.env.VITE_SERVER_PORT
    wsHost = `${window.location.hostname}:${serverPort}`
  }
  
  const endpoint = conn.mode === 'exec' ? 'exec' : 'ssh'
  const rolePrefix = conn.isAdmin ? 'admin' : 'user'
  const wsUrl = conn.shareToken
    ? `${protocol}//${wsHost}/api/v1/public/instance-shares/${encodeURIComponent(conn.shareToken)}/${endpoint}`
    : `${protocol}//${wsHost}/api/v1/${rolePrefix}/instances/${conn.instanceId}/${endpoint}?token=${encodeURIComponent(token)}`
  
  const escapeHtml = (str) => str.replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/"/g,'&quot;')
  const sshTitle = escapeHtml(t('user.instanceDetail.sshTerminalTitle', { name: conn.instanceName }))
  const sshReconnectLabel = escapeHtml(t('user.instanceDetail.sshReconnect'))
  const sshCloseLabel = escapeHtml(t('user.instanceDetail.sshClose'))
  const sshConnectingMsg = escapeHtml(t('user.instanceDetail.sshConnecting'))
  const sshConnectedMsg = escapeHtml(t('user.instanceDetail.sshConnected'))
  const sshWebSocketErrorMsg = escapeHtml(t('user.instanceDetail.sshWebSocketError'))
  const sshDisconnectedMsg = escapeHtml(t('user.instanceDetail.sshDisconnected'))
  const sshReconnectingMsg = escapeHtml(t('user.instanceDetail.sshReconnecting'))
  const sshClosedNormallyMsg = escapeHtml(t('user.instanceDetail.sshClosedNormally'))
  const isDarkTheme = document.documentElement.classList.contains('dark')
  const popupTerminalBg = '#000000'
  const popupHeaderBg = isDarkTheme ? '#162032' : '#ffffff'
  const popupHeaderText = isDarkTheme ? '#e2e8f0' : '#1f2937'
  const popupHeaderBorder = isDarkTheme ? 'rgba(22, 163, 74, 0.2)' : '#e0e0e0'
  const popupReconnectBg = '#16a34a'
  const popupReconnectHover = '#15803d'
  const popupCloseBg = isDarkTheme ? '#334155' : '#f56c6c'
  const popupCloseHover = isDarkTheme ? '#475569' : '#f78989'
  
  // 创建新窗口HTML内容
  const htmlContent = `<!DOCTYPE html>
<html>
<head>
  <title>${sshTitle}</title>
  <meta charset="UTF-8">
  <style>
    * { margin: 0; padding: 0; box-sizing: border-box; }
    body { 
      background-color: ${popupTerminalBg}; 
      font-family: Arial, sans-serif;
      overflow: hidden;
      display: flex;
      flex-direction: column;
      height: 100vh;
    }
    .header {
      background-color: ${popupHeaderBg};
      color: ${popupHeaderText};
      padding: 12px 20px;
      font-size: 14px;
      font-weight: 500;
      border-bottom: 1px solid ${popupHeaderBorder};
      box-shadow: 0 1px 4px rgba(0,0,0,0.1);
      display: flex;
      justify-content: space-between;
      align-items: center;
    }
    .header-title {
      flex: 1;
    }
    .header-buttons {
      display: flex;
      gap: 8px;
    }
    .btn {
      padding: 6px 12px;
      border: none;
      border-radius: 4px;
      cursor: pointer;
      font-size: 12px;
      font-weight: 500;
      transition: all 0.2s;
    }
    .btn-reconnect {
      background-color: ${popupReconnectBg};
      color: white;
    }
    .btn-reconnect:hover {
      background-color: ${popupReconnectHover};
    }
    .btn-close {
      background-color: ${popupCloseBg};
      color: white;
    }
    .btn-close:hover {
      background-color: ${popupCloseHover};
    }
    .terminal-container {
      flex: 1;
      padding: 10px;
      overflow: hidden;
    }
    #terminal {
      width: 100%;
      height: 100%;
      /* 确保文本可选 */
      -webkit-user-select: text;
      user-select: text;
    }
    /* ── 右键上下文菜单 ────────────────────────────── */
    .terminal-context-menu {
      position: fixed;
      z-index: 99999;
      min-width: 200px;
      background: ${isDarkTheme ? '#1e293b' : '#ffffff'};
      border: 1px solid ${isDarkTheme ? '#334155' : '#e4e7ed'};
      border-radius: 8px;
      box-shadow: 0 6px 16px rgba(0, 0, 0, 0.18);
      padding: 4px 0;
      font-size: 13px;
      display: none;
      color: ${isDarkTheme ? '#e2e8f0' : '#303133'};
    }
    .terminal-context-menu.visible { display: block; }
    .menu-item {
      display: flex;
      justify-content: space-between;
      align-items: center;
      padding: 8px 16px;
      cursor: pointer;
      transition: background 0.1s;
    }
    .menu-item:hover {
      background: ${isDarkTheme ? '#334155' : '#f5f7fa'};
    }
    .menu-label { flex: 1; }
    .menu-shortcut {
      margin-left: 24px;
      color: ${isDarkTheme ? '#94a3b8' : '#909399'};
      font-size: 12px;
    }
    .menu-divider {
      height: 1px;
      background: ${isDarkTheme ? '#334155' : '#ebeef5'};
      margin: 4px 0;
    }
  </style>
  <link rel="stylesheet" href="https://unpkg.com/xterm@5.3.0/css/xterm.css">
</head>
<body>
  <div class="header">
    <div class="header-title">${sshTitle}</div>
    <div class="header-buttons">
      <button class="btn btn-reconnect" onclick="reconnectSSH()">${sshReconnectLabel}</button>
      <button class="btn btn-close" onclick="window.close()">${sshCloseLabel}</button>
    </div>
  </div>
  <div class="terminal-container">
    <div id="terminal"></div>
  </div>
  <!-- 右键上下文菜单 -->
  <div id="ctxMenu" class="terminal-context-menu">
    <div class="menu-item" data-action="copy">
      <span class="menu-label">${escapeHtml(t('common.copy') || 'Copy')}</span>
      <span class="menu-shortcut" id="copyShortcut">Ctrl+Shift+C</span>
    </div>
    <div class="menu-item" data-action="paste">
      <span class="menu-label">${escapeHtml(t('common.paste') || 'Paste')}</span>
      <span class="menu-shortcut" id="pasteShortcut">Ctrl+Shift+V</span>
    </div>
    <div class="menu-divider"></div>
    <div class="menu-item" data-action="selectAll">
      <span class="menu-label">${escapeHtml(t('common.selectAll') || 'Select All')}</span>
    </div>
  </div>
  <script src="https://unpkg.com/xterm@5.3.0/lib/xterm.js"></${'script'}>
  <script src="https://unpkg.com/xterm-addon-fit@0.8.0/lib/xterm-addon-fit.js"></${'script'}>
  <script src="https://unpkg.com/xterm-addon-web-links@0.9.0/lib/xterm-addon-web-links.js"></${'script'}>
  <script src="https://unpkg.com/xterm-addon-unicode11@0.8.0/lib/xterm-addon-unicode11.js"></${'script'}>
  <script>
    (function() {
      const isMac = navigator.platform.toUpperCase().indexOf('MAC') >= 0;
      document.getElementById('copyShortcut').textContent = isMac ? '\u2318C' : 'Ctrl+Shift+C';
      document.getElementById('pasteShortcut').textContent = isMac ? '\u2318V' : 'Ctrl+Shift+V';

      let websocket = null;
      let heartbeatInterval = null;
      let reconnectTimeout = null;
      let isIntentionallyClosed = false;
      
      const terminal = new window.Terminal({
        cursorBlink: true,
        fontSize: 14,
        fontFamily: 'Monaco, Menlo, "Courier New", monospace',
        allowMouseReporting: true,
        rightClickSelectsWord: false,
        macOptionIsMeta: true,
        macOptionClickForcesSelection: true,
        theme: {
          background: '${popupTerminalBg}',
          foreground: '#d4d4d4',
          cursor: '#d4d4d4',
          black: '#000000',
          red: '#cd3131',
          green: '#0dbc79',
          yellow: '#e5e510',
          blue: '#2472c8',
          magenta: '#bc3fbc',
          cyan: '#11a8cd',
          white: '#e5e5e5',
          brightBlack: '#666666',
          brightRed: '#f14c4c',
          brightGreen: '#23d18b',
          brightYellow: '#f5f543',
          brightBlue: '#3b8eea',
          brightMagenta: '#d670d6',
          brightCyan: '#29b8db',
          brightWhite: '#e5e5e5'
        },
        rows: 24,
        cols: 80,
        scrollback: 1000,
        convertEol: false
      });
      
      const fitAddon = new window.FitAddon.FitAddon();
      terminal.loadAddon(fitAddon);

      // Web 链接识别
      try {
        const weblinks = new window.WebLinksAddon.WebLinksAddon(function(event, uri) {
          event.preventDefault();
          window.open(uri, '_blank', 'noopener,noreferrer');
        });
        terminal.loadAddon(weblinks);
      } catch(e) { /* ignore if not available */ }

      // Unicode 11 支持
      try {
        const unicode11 = new window.Unicode11Addon.Unicode11Addon();
        terminal.loadAddon(unicode11);
        terminal.unicode.activeVersion = '11';
      } catch(e) { /* ignore if not available */ }

      terminal.open(document.getElementById('terminal'));

      // ── 复制/粘贴辅助函数 ────────────────────────────────────────
      function copySelectionToClipboard() {
        var selection = terminal.getSelection();
        if (!selection) return;
        function legacyCopy() {
          var previousFocus = document.activeElement;
          var textarea = document.createElement('textarea');
          textarea.value = selection;
          textarea.style.position = 'fixed';
          textarea.style.opacity = '0';
          document.body.appendChild(textarea);
          textarea.select();
          try { document.execCommand('copy'); } finally {
            textarea.remove();
            if (previousFocus) previousFocus.focus();
          }
        }
        if (navigator.clipboard && window.isSecureContext) {
          navigator.clipboard.writeText(selection).catch(legacyCopy);
        } else legacyCopy();
      }

      var pastePending = false;
      async function pasteFromClipboard() {
        if (pastePending || !websocket || websocket.readyState !== WebSocket.OPEN) return;
        pastePending = true;
        var pasteSocket = websocket;
        try {
          var text;
          if (navigator.clipboard && window.isSecureContext) {
            try { text = await navigator.clipboard.readText(); } catch (e) {}
          }
          if (text === undefined) {
            text = await new Promise(function(resolve) {
              var dialog = document.createElement('dialog');
              var hint = document.createElement('p');
              hint.textContent = ${JSON.stringify(t('common.terminalPasteHint'))};
              var input = document.createElement('textarea');
              input.rows = 6;
              input.cols = 50;
              var send = document.createElement('button');
              send.textContent = ${JSON.stringify(t('common.paste'))};
              var cancel = document.createElement('button');
              cancel.textContent = ${JSON.stringify(t('common.cancel'))};
              function finish(value) { dialog.close(); dialog.remove(); resolve(value); }
              send.onclick = function() { finish(input.value); };
              cancel.onclick = function() { finish(null); };
              dialog.oncancel = function(event) { event.preventDefault(); finish(null); };
              dialog.append(hint, input, document.createElement('br'), send, cancel);
              document.body.appendChild(dialog);
              dialog.showModal();
              input.focus();
            });
          }
          if (text !== null && websocket === pasteSocket && pasteSocket.readyState === WebSocket.OPEN) {
            terminal.paste(text);
          }
        } finally { pastePending = false; terminal.focus(); }
      }

      // ── 右键上下文菜单 ────────────────────────────────────────────
      const ctxMenu = document.getElementById('ctxMenu');
      const termEl = document.getElementById('terminal');

      // Clipboard API reads are blocked on HTTP and in several embedded
      // browsers, but a user initiated paste event still carries plain text.
      // Capture it before xterm handles the event so Web SSH works in both
      // secure and non-secure pages.
      termEl.addEventListener('paste', function(e) {
        if (!websocket || websocket.readyState !== WebSocket.OPEN) return;
        var data = e.clipboardData;
        var text = null;
        try {
          text = data && typeof data.getData === 'function'
            ? data.getData('text/plain') : null;
        } catch (_) {
          return;
        }
        if (typeof text !== 'string') return;
        e.preventDefault();
        e.stopPropagation();
        terminal.paste(text);
      }, true);

      function hideCtxMenu() { ctxMenu.classList.remove('visible'); }

      termEl.addEventListener('contextmenu', function(e) {
        e.preventDefault();
        var rect = termEl.getBoundingClientRect();
        ctxMenu.style.left = e.clientX + 'px';
        ctxMenu.style.top = e.clientY + 'px';
        ctxMenu.classList.add('visible');
      });

      termEl.addEventListener('mousedown', function(e) {
        if (e.button === 1) {
          e.preventDefault();
          pasteFromClipboard();
        }
        if (e.button !== 2) {
          hideCtxMenu();
        }
      });

      ctxMenu.addEventListener('click', function(e) {
        var item = e.target.closest('.menu-item');
        if (!item) return;
        var action = item.getAttribute('data-action');
        if (action === 'copy') copySelectionToClipboard();
        else if (action === 'paste') pasteFromClipboard();
        else if (action === 'selectAll') terminal.selectAll();
        hideCtxMenu();
      });

      document.addEventListener('click', hideCtxMenu);

      // ── 键盘快捷键 ────────────────────────────────────────────────
      terminal.attachCustomKeyEventHandler(function(event) {
        if (event.type !== 'keydown') return true;
        var hasSelection = terminal.hasSelection();
        var ctrlOrCmd = isMac ? event.metaKey : event.ctrlKey;
        var shift = event.shiftKey;

        if (ctrlOrCmd && shift && event.code === 'KeyC') {
          copySelectionToClipboard();
          return false;
        }
        if (isMac && event.metaKey && !shift && event.code === 'KeyC') {
          if (hasSelection) { copySelectionToClipboard(); return false; }
          return true;
        }
        if (event.ctrlKey && event.code === 'Insert') {
          copySelectionToClipboard();
          return false;
        }
        if (event.shiftKey && event.code === 'Insert') {
          return true;
        }
        if (ctrlOrCmd && shift && event.code === 'KeyV') {
          event.preventDefault();
          event.stopPropagation();
          pasteFromClipboard();
          return false;
        }
        return true;
      });

      terminal.onSelectionChange(function() {});

      setTimeout(function() { 
        fitAddon.fit(); 
        terminal.focus();
      }, 100);
      
      window.addEventListener('resize', function() { 
        fitAddon.fit(); 
      });
      
      // 启动心跳保活
      function startHeartbeat() {
        stopHeartbeat();
        heartbeatInterval = setInterval(function() {
          if (websocket && websocket.readyState === WebSocket.OPEN) {
            try {
              websocket.send(JSON.stringify({ type: 'ping' }));
            } catch (error) {
              console.error('发送心跳失败:', error);
            }
          }
        }, 30000); // 每30秒发送一次心跳
      }
      
      // 停止心跳
      function stopHeartbeat() {
        if (heartbeatInterval) {
          clearInterval(heartbeatInterval);
          heartbeatInterval = null;
        }
        if (reconnectTimeout) {
          clearTimeout(reconnectTimeout);
          reconnectTimeout = null;
        }
      }
      
      // 连接WebSocket
      function connectWebSocket() {
        terminal.writeln('${sshConnectingMsg}');
        
        const socket = new WebSocket('${wsUrl}');
        websocket = socket;
        websocket.binaryType = 'arraybuffer';
        
        websocket.onopen = function() {
          if (websocket !== socket || isIntentionallyClosed) return;
          terminal.writeln('\x1b[32m${sshConnectedMsg}\x1b[0m');
          terminal.focus();
          websocket.send(JSON.stringify({
            type: 'resize',
            cols: terminal.cols,
            rows: terminal.rows
          }));
          startHeartbeat();
        };
        
        websocket.onmessage = function(event) {
          if (websocket !== socket || isIntentionallyClosed) return;
          if (event.data instanceof ArrayBuffer) {
            const uint8Array = new Uint8Array(event.data);
            terminal.write(uint8Array);
          } else {
            terminal.write(event.data);
          }
        };
        
        websocket.onerror = function() {
          if (websocket !== socket || isIntentionallyClosed) return;
          terminal.writeln('\x1b[31m${sshWebSocketErrorMsg}\x1b[0m');
        };
        
        websocket.onclose = function(event) {
          if (websocket !== socket || isIntentionallyClosed) return;
          stopHeartbeat();
          if (event.code !== 1000) {
            terminal.writeln('\x1b[33m${sshDisconnectedMsg}\x1b[0m');
            
            // 如果不是主动关闭，尝试自动重连
            if (!isIntentionallyClosed) {
              terminal.writeln('\x1b[33m${sshReconnectingMsg}\x1b[0m');
              reconnectTimeout = setTimeout(function() {
                if (websocket === socket && !isIntentionallyClosed) reconnectSSH();
              }, 3000);
            }
          } else {
            terminal.writeln('\x1b[32m${sshClosedNormallyMsg}\x1b[0m');
          }
        };
        
      }

      // Bind input once for the terminal lifetime, not once per connection.
      terminal.onData(function(data) {
        if (websocket && websocket.readyState === WebSocket.OPEN) {
          websocket.send(data);
        }
      });
      
      // 重连函数
      window.reconnectSSH = function() {
        isIntentionallyClosed = false;
        stopHeartbeat();
        
        if (websocket) {
          websocket.close();
          websocket = null;
        }
        
        terminal.clear();
        connectWebSocket();
      };
      
      // 初始连接
      connectWebSocket();
      
      window.addEventListener('beforeunload', function() {
        isIntentionallyClosed = true;
        stopHeartbeat();
        if (websocket) {
          websocket.close();
        }
      });
    })();
  </${'script'}>
</body>
</html>`
  
  const width = 1000
  const height = 700
  const left = Math.max(0, (screen.width - width) / 2)
  const top = Math.max(0, (screen.height - height) / 2)
  
  const newWindow = window.open(
    'about:blank',
    `ssh-terminal-${conn.shareToken || conn.instanceId}`,
    `width=${width},height=${height},left=${left},top=${top},resizable=yes,scrollbars=no,menubar=no,toolbar=no,location=no,status=no`
  )
  
  if (newWindow) {
    newWindow.document.open()
    newWindow.document.write(htmlContent)
    newWindow.document.close()
  } else {
    ElMessage.error(t('common.popupBlocked'))
  }
}
</script>

<style scoped>
/* SSH终端对话框样式 */
.ssh-terminal-dialog :deep(.el-dialog__header) {
  padding: 0;
  margin: 0;
  border-bottom: 1px solid #e0e0e0;
}

.ssh-dialog-header {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 12px 20px;
  background-color: #ffffff;
}

.ssh-dialog-content {
  flex: 1;
  min-width: 0;
  background-color: var(--terminal-bg);
  border-radius: 4px;
  overflow: hidden;
  display: flex;
  flex-direction: column;
}

.terminal-panel,
.sftp-panel {
  flex: 1 1 600px;
  min-height: 0;
}

.sftp-panel {
  background-color: var(--el-bg-color-overlay);
  padding: 10px;
  overflow: auto;
}

.ssh-terminal-dialog :deep(.el-dialog__body) {
  padding: 0;
}

.ssh-terminal-dialog :deep(.el-dialog) {
  border-radius: 8px;
}

/* 最小化SSH终端样式 - 右下角悬浮 */
.ssh-minimized-container {
  position: fixed;
  right: 20px;
  z-index: 9999;
  background-color: #ffffff;
  border-radius: 8px;
  box-shadow: 0 4px 16px rgba(0, 0, 0, 0.15);
  cursor: pointer;
  transition: all 0.3s ease;
  border: 1px solid #e0e0e0;
}

.ssh-minimized-container:hover {
  box-shadow: 0 6px 20px rgba(0, 0, 0, 0.2);
  transform: translateY(-2px);
}

.ssh-minimized-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding: 12px 16px;
  color: #000000;
  font-size: 14px;
  font-weight: 600;
  min-width: 280px;
  background-color: #ffffff;
  border-radius: 8px;
}

.ssh-minimized-header span {
  flex: 1;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  margin-right: 10px;
}

.ssh-minimized-header .close-btn {
  color: #666666;
  padding: 4px;
}

.ssh-minimized-header .close-btn:hover {
  color: #000000;
  background-color: #f0f0f0;
}
</style>
