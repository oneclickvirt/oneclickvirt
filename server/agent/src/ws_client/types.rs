// WebSocket frame and session types for the agent WebSocket client.
use serde::{Deserialize, Serialize};
use std::os::unix::io::OwnedFd;
use std::sync::Arc;
use tokio::io::unix::AsyncFd;
use tokio::sync::{OwnedSemaphorePermit, mpsc, watch};

/// Generic envelope used for all frames.
#[derive(Serialize, Deserialize, Debug)]
pub(super) struct WsFrameLocal {
    #[serde(rename = "type")]
    pub(super) msg_type: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub(super) id: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub(super) payload: Option<serde_json::Value>,
}

/// Payload received in `exec_req` frames.
#[derive(Deserialize, Debug)]
pub(super) struct ExecReqPayload {
    #[serde(rename = "command")]
    pub(super) cmd: String,
    #[serde(default)]
    timeout_seconds: Option<u64>,
}

impl ExecReqPayload {
    pub(super) fn timeout(&self) -> std::time::Duration {
        let seconds = self
            .timeout_seconds
            .filter(|s| (1..=172_800).contains(s))
            .unwrap_or(300);
        std::time::Duration::from_secs(seconds)
    }
}

#[test]
fn exec_timeout_is_optional_and_bounded() {
    for (value, seconds) in [
        (None, 300),
        (Some(0), 300),
        (Some(900), 900),
        (Some(172_800), 172_800),
        (Some(172_801), 300),
    ] {
        let mut payload = serde_json::json!({"command": "true"});
        if let Some(timeout) = value {
            payload["timeout_seconds"] = serde_json::json!(timeout);
        }
        let request: ExecReqPayload = serde_json::from_value(payload).unwrap();
        assert_eq!(request.timeout().as_secs(), seconds);
    }
}

/// Payload sent in `exec_resp` frames.
#[derive(Serialize, Debug)]
pub(super) struct ExecRespPayload {
    pub(super) stdout: String,
    pub(super) stderr: String,
    pub(super) exit_code: i32,
}

/// Restricted in-process API request. The body stays in the authenticated
/// WebSocket frame and is never passed through a shell or process argument.
#[derive(Deserialize)]
pub(super) struct ApiReqPayload {
    pub(super) method: String,
    pub(super) path: String,
    pub(super) body: Option<serde_json::Value>,
}

#[derive(Serialize)]
pub(super) struct ApiRespPayload {
    pub(super) status: u16,
    pub(super) body: serde_json::Value,
}

/// Payload sent in the initial `info` frame.
#[derive(Serialize, Debug)]
pub(super) struct InfoPayload {
    pub(super) hostname: String,
    pub(super) version: String,
    pub(super) capabilities: serde_json::Value,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub(super) secret: Option<String>,
}

#[derive(Deserialize, Debug)]
pub(super) struct ShellOpenPayload {
    pub(super) cols: Option<u16>,
    pub(super) rows: Option<u16>,
}

#[derive(Deserialize, Debug)]
pub(super) struct ShellDataPayload {
    pub(super) data: String,
}

#[derive(Deserialize, Debug)]
pub(super) struct ShellResizePayload {
    pub(super) cols: Option<u16>,
    pub(super) rows: Option<u16>,
}

/// Shell session handle using a real PTY (pseudo-terminal).
/// `master` is the PTY master fd wrapped in AsyncFd for async I/O.
/// `stdin_tx` sends ordered input bytes to a dedicated writer task.
/// `child_pid` is used for SIGWINCH (resize) and killpg (close).
#[derive(Clone)]
pub(super) struct ShellHandle {
    pub(super) stdin_tx: mpsc::Sender<Vec<u8>>,
    pub(super) master: Arc<AsyncFd<OwnedFd>>,
    pub(super) child_pid: u32,
    pub(super) _permit: Arc<OwnedSemaphorePermit>,
    pub(super) cancel: watch::Sender<bool>,
}

impl ShellHandle {
    pub(super) fn cancel(&self) {
        self.cancel.send_replace(true);
    }
}
