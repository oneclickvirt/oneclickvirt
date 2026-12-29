// WebSocket connection handler for the agent WebSocket client.
use axum::{
    Router,
    body::{Body, to_bytes},
    http::{Method, Request, header},
};
use futures_util::{SinkExt, StreamExt};
use std::collections::HashMap;
use std::fs::OpenOptions;
use std::os::unix::io::AsRawFd;
use std::sync::Arc;
use std::time::{Duration, SystemTime, UNIX_EPOCH};
use tokio::sync::{Mutex, Semaphore, mpsc, oneshot, watch};
use tokio_tungstenite::tungstenite::Message;
use tower::ServiceExt;
use tracing::{info, warn};

use super::shell::{open_shell_session, pty_resize};
use super::types::*;
use crate::tunnel::{
    SessionMap, WsFrame, handle_binary_frame, handle_tunnel_close, handle_tunnel_eof,
    handle_tunnel_keepalive, handle_tunnel_open,
};

struct ConnectionLimits {
    exec: Arc<Semaphore>,
    shell: Arc<Semaphore>,
}

// A kernel can provide binder_linux without the binder filesystem. ReDroid
// needs a separate set of binder devices per guest, never the host's devices.
fn binderfs_available(registered: bool, loaded: bool, loadable: bool, config: &str) -> bool {
    registered
        || (!loaded
            && loadable
            && !config.lines().any(|line| {
                matches!(
                    line,
                    "# CONFIG_ANDROID_BINDERFS is not set" | "CONFIG_ANDROID_BINDERFS=n"
                )
            }))
}

// Linux arm64 rejects PER_LINUX32 with EINVAL when it cannot execute
// AArch32 binaries. Missing util-linux or seccomp denial is inconclusive.
fn arm32_probe_result(success: bool, stdout: &str, stderr: &str) -> Option<bool> {
    let mode = stdout.trim();
    if success && mode.starts_with("armv") && mode.ends_with('l') {
        Some(true)
    } else if !success && stderr.contains("personality") && stderr.contains("Invalid argument") {
        Some(false)
    } else {
        None
    }
}

fn arm32_el0(architecture: &str) -> Option<bool> {
    if architecture != "arm64" || !cfg!(target_os = "linux") {
        return None;
    }
    let output = std::process::Command::new("setarch")
        .env("LC_ALL", "C")
        .args(["linux32", "uname", "-m"])
        .output()
        .ok()?;
    arm32_probe_result(
        output.status.success(),
        &String::from_utf8_lossy(&output.stdout),
        &String::from_utf8_lossy(&output.stderr),
    )
}

// Android 16 libcutils accepts memfd only if sealing and the legacy
// ASHMEM_GET_SIZE ioctl both work. A generic Linux memfd is insufficient.
#[cfg(target_os = "linux")]
fn ashmem_compat() -> Option<bool> {
    use std::os::fd::{AsRawFd, FromRawFd, OwnedFd};
    use std::os::unix::fs::FileTypeExt;
    if std::fs::metadata("/dev/ashmem").is_ok_and(|m| m.file_type().is_char_device()) {
        return Some(true);
    }
    let probe = || -> std::io::Result<bool> {
        // SAFETY: the name is NUL terminated. OwnedFd takes sole ownership
        // after checking for -1 and closes the descriptor on all return paths.
        let raw = unsafe {
            libc::memfd_create(
                c"ocv-ashmem".as_ptr(),
                libc::MFD_ALLOW_SEALING | libc::MFD_CLOEXEC,
            )
        };
        if raw < 0 {
            return Err(std::io::Error::last_os_error());
        }
        let fd = unsafe { OwnedFd::from_raw_fd(raw) };
        const F_SEAL_FUTURE_WRITE: libc::c_int = 0x10;
        // SAFETY: the fd is live and these operations take scalar arguments.
        let size = unsafe {
            if libc::ftruncate(fd.as_raw_fd(), 4096) != 0
                || libc::fcntl(fd.as_raw_fd(), libc::F_ADD_SEALS, F_SEAL_FUTURE_WRITE) != 0
            {
                return Err(std::io::Error::last_os_error());
            }
            libc::ioctl(fd.as_raw_fd(), 0x7704, 0)
        };
        if size < 0 {
            return Err(std::io::Error::last_os_error());
        }
        Ok(size == 4096)
    };
    match probe() {
        Ok(value) => Some(value),
        Err(e)
            if matches!(
                e.raw_os_error(),
                Some(libc::EINVAL | libc::ENOTTY | libc::ENOSYS)
            ) =>
        {
            Some(false)
        }
        Err(_) => None,
    }
}

#[cfg(not(target_os = "linux"))]
fn ashmem_compat() -> Option<bool> {
    None
}

fn free_space_mb(path: &str) -> Option<i64> {
    std::ffi::CString::new(path).ok().and_then(|root| unsafe {
        let mut stats: libc::statvfs = std::mem::zeroed();
        if libc::statvfs(root.as_ptr(), &mut stats) == 0 {
            Some((stats.f_bavail as u128 * stats.f_frsize as u128 / 1_048_576) as i64)
        } else {
            None
        }
    })
}

// A separate Docker data disk is common on small VPS root filesystems.
// Do not expose the daemon path in the info frame or block WS startup.
fn docker_free_mb(root: &str) -> Option<i64> {
    let root = root.trim();
    if !root.starts_with('/') || root.contains(['\n', '\r']) {
        return None;
    }
    free_space_mb(&format!("{root}/volumes")).or_else(|| free_space_mb(root))
}

async fn docker_volume_space() -> Option<i64> {
    let output = tokio::time::timeout(
        Duration::from_secs(3),
        tokio::process::Command::new("docker")
            .args(["info", "--format", "{{.DockerRootDir}}"])
            .kill_on_drop(true)
            .output(),
    )
    .await
    .ok()?
    .ok()?;
    if !output.status.success() {
        return None;
    }
    docker_free_mb(std::str::from_utf8(&output.stdout).ok()?)
}

fn detect_host_capabilities() -> serde_json::Value {
    let architecture = match std::env::consts::ARCH {
        "x86_64" => "amd64",
        "aarch64" => "arm64",
        other => other,
    };
    let kernel_version = std::process::Command::new("uname")
        .arg("-r")
        .output()
        .ok()
        .map(|output| String::from_utf8_lossy(&output.stdout).trim().to_string())
        .unwrap_or_default();
    let kvm_readable_writable = OpenOptions::new()
        .read(true)
        .write(true)
        .open("/dev/kvm")
        .is_ok();
    let binder_loaded = std::path::Path::new("/sys/module/binder_linux").exists()
        || std::path::Path::new("/sys/module/binder").exists();
    let registered = std::fs::read_to_string("/proc/filesystems")
        .is_ok_and(|s| s.split_whitespace().any(|v| v == "binder"));
    let loadable = !registered
        && !binder_loaded
        && unsafe { libc::geteuid() } == 0
        && std::process::Command::new("modprobe")
            .args(["-n", "binder_linux"])
            .output()
            .is_ok_and(|out| out.status.success());
    let config = if loadable {
        std::fs::read_to_string(format!("/boot/config-{kernel_version}")).unwrap_or_default()
    } else {
        String::new()
    };
    let binder_linux = binderfs_available(registered, binder_loaded, loadable, &config);
    let ashmem_linux = std::path::Path::new("/sys/module/ashmem_linux").exists()
        || std::path::Path::new("/sys/module/ashmem").exists();
    let privileged_containers = unsafe { libc::geteuid() } == 0;
    let seccomp_mode = std::fs::read_to_string("/proc/self/status")
        .ok()
        .and_then(|status| {
            status.lines().find_map(|line| {
                line.strip_prefix("Seccomp:")
                    .and_then(|value| value.trim().parse::<u32>().ok())
            })
        })
        .unwrap_or(u32::MAX);
    // When the Agent itself runs inside a regular container, /proc/self/status
    // describes the Agent sandbox rather than the host Docker daemon. A root
    // Agent with a reachable Docker/Podman socket can still request
    // `seccomp=unconfined` for the guest, so use that runtime capability as a
    // fallback instead of permanently hiding iDroid on every containerized
    // Agent deployment.
    let runtime_socket_available = [
        "/var/run/docker.sock",
        "/run/docker.sock",
        "/run/podman/podman.sock",
    ]
    .iter()
    .any(|path| std::path::Path::new(path).exists());
    let seccomp_unconfined = seccomp_mode == 0
        || (seccomp_mode != u32::MAX && privileged_containers && runtime_socket_available);
    let total_cpu_cores = std::thread::available_parallelism()
        .map(|cores| cores.get())
        .unwrap_or_default();
    let total_memory_mb = std::fs::read_to_string("/proc/meminfo")
        .ok()
        .and_then(|text| {
            text.lines().find_map(|line| {
                line.strip_prefix("MemTotal:")?
                    .split_whitespace()
                    .next()?
                    .parse::<u64>()
                    .ok()
            })
        })
        .unwrap_or_default()
        / 1024;
    let available_disk_mb = free_space_mb("/").unwrap_or_default();
    let observed_at = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|duration| duration.as_secs().to_string())
        .unwrap_or_default();
    serde_json::json!({
        "architecture": architecture,
        "kernelVersion": kernel_version,
        "kvmReadableWritable": kvm_readable_writable,
        "binderLinux": binder_linux,
        "binderFS": binder_linux,
        "arm32EL0": arm32_el0(architecture),
        "ashmemLinux": ashmem_linux,
        "ashmemCompat": ashmem_compat(),
        "privilegedContainers": privileged_containers,
        "seccompUnconfined": seccomp_unconfined,
        "totalMemoryMB": total_memory_mb,
        "totalCpuCores": total_cpu_cores,
        "availableDiskMB": available_disk_mb,
        "source": "agent",
        "observedAt": observed_at,
    })
}

fn new_connection_limits() -> ConnectionLimits {
    ConnectionLimits {
        exec: Arc::new(Semaphore::new(10)),
        shell: Arc::new(Semaphore::new(5)),
    }
}

pub(super) async fn handle_connection<S>(
    ws_stream: tokio_tungstenite::WebSocketStream<S>,
    secret: &str,
    api_router: Router,
    api_token: String,
) -> Result<(), String>
where
    S: tokio::io::AsyncRead + tokio::io::AsyncWrite + Unpin + Send + 'static,
{
    let (mut write, mut read) = ws_stream.split();

    // ── Dual-priority write channels ──────────────────────────────────────
    // hi: control messages (pong, exec_resp, tunnel_ack/close, info, shell)
    //     — small capacity to apply back-pressure early on control floods.
    // lo: tunnel binary data — larger capacity to absorb bulk TCP bursts
    //     without blocking control frames.
    let (ws_tx_hi, mut ws_rx_hi) = mpsc::channel::<Message>(64);
    let (ws_tx_lo, mut ws_rx_lo) = mpsc::channel::<Message>(512);
    let (write_done_tx, mut write_done_rx) = oneshot::channel::<()>();

    // Forwarder: always drain hi-priority channel first.
    // ── Critical: write.send() is wrapped in a 15 s timeout.
    // If the underlying TCP send buffer is full (e.g. server stopped
    // reading), SplitSink::send() can block indefinitely.  A timeout
    // here breaks the deadlock: the forwarder exits → mpsc channels
    // close → all senders get errors → handle_connection returns →
    // run_ws_client reconnects with backoff.
    let write_task = tokio::spawn(async move {
        loop {
            let msg = match ws_rx_hi.try_recv() {
                Ok(msg) => Some(msg),
                Err(mpsc::error::TryRecvError::Empty) => {
                    tokio::select! {
                        m = ws_rx_hi.recv() => m,
                        m = ws_rx_lo.recv() => m,
                    }
                }
                Err(mpsc::error::TryRecvError::Disconnected) => match ws_rx_lo.recv().await {
                    Some(msg) => Some(msg),
                    None => break,
                },
            };
            match msg {
                Some(msg) => {
                    match tokio::time::timeout(Duration::from_secs(15), write.send(msg)).await {
                        Ok(Ok(())) => {} // write succeeded
                        Ok(Err(_)) => {
                            warn!("write.send returned error, closing write forwarder");
                            break;
                        }
                        Err(_elapsed) => {
                            warn!(
                                "write.send timed out (15 s), closing write forwarder to trigger reconnect"
                            );
                            break;
                        }
                    }
                }
                None => break,
            }
        }
        let _ = write_done_tx.send(());
    });

    // Shared session map for tunnel routing
    let sessions: SessionMap = Arc::new(Mutex::new(HashMap::new()));
    let shell_sessions: Arc<Mutex<HashMap<String, ShellHandle>>> =
        Arc::new(Mutex::new(HashMap::new()));

    // Limit concurrent command executions to 10 to prevent the agent from
    // spawning an unbounded number of processes when the controller sends
    // many commands in rapid succession.
    // Keep admission control scoped to this authenticated WebSocket.  A
    // process-wide semaphore lets a busy Provider consume the command budget
    // of unrelated Providers, which turns one node's load into cross-node
    // timeouts.  Reconnects intentionally get a fresh budget; the old
    // connection's tasks are cancelled during connection cleanup.
    let limits = new_connection_limits();
    let exec_permits = limits.exec.clone();
    let exec_tasks: Arc<Mutex<HashMap<String, watch::Sender<bool>>>> =
        Arc::new(Mutex::new(HashMap::new()));
    let api_tasks: Arc<Mutex<HashMap<String, watch::Sender<bool>>>> =
        Arc::new(Mutex::new(HashMap::new()));
    let api_permits: Arc<Semaphore> = Arc::new(Semaphore::new(8));

    // Limit concurrent tunnel open operations to 20 to prevent resource
    // exhaustion (file descriptors, memory, CPU) when the controller rapidly
    // toggles remote connections on the node.  Each tunnel_open spawns a TCP
    // connection and multiple forwarding tasks; without a bound, rapid toggle
    // sequences can cause the agent to become unresponsive.
    let tunnel_permits: Arc<Semaphore> = Arc::new(Semaphore::new(20));

    // Limit concurrent shell sessions to 5 to prevent resource exhaustion
    // when the controller rapidly opens/closes admin terminals.
    // Shell sessions have the same per-connection ownership boundary as exec
    // requests.  Do not let one Provider exhaust the terminal budget of all
    // other Agent connections in this process.
    let shell_permits = limits.shell.clone();

    // ── Anti-DPI noise sender ───────────────────────────────────────────
    // Periodically sends random-length noise frames ("nop" type) at
    // irregular intervals (45-120s) to break traffic-analysis signatures.
    // Interval is deliberately long so the noise does NOT produce a
    // recognisable high-frequency heartbeat (which would itself become
    // a fingerprint).  The payload field key is randomised each cycle to
    // prevent structural matching on {"h":"..."}-style patterns.
    let noise_tx = ws_tx_hi.clone();
    let noise_task = tokio::spawn(async move {
        // Randomise field key pool; pick one per cycle.
        const NOISE_KEYS: &[&str] = &["d", "v", "p", "r", "c", "b", "m", "x", "e", "q"];
        loop {
            let delay_secs = 45 + (rand::random::<u64>() % 76); // 45-120 s
            tokio::time::sleep(std::time::Duration::from_secs(delay_secs)).await;
            let noise_len = rand::random::<usize>() % 513; // 0-512 bytes
            let noise: Vec<u8> = (0..noise_len).map(|_| rand::random::<u8>()).collect();
            // Pick a random field key for the payload so consecutive noise
            // frames don't share the same JSON structure.
            let key_idx = (rand::random::<usize>()) % NOISE_KEYS.len();
            let key = NOISE_KEYS[key_idx];
            let frame = WsFrame {
                msg_type: "nop".to_string(),
                id: None,
                payload: if noise.is_empty() {
                    None
                } else {
                    // Encode as hex string for JSON compatibility
                    let hex: String = noise.iter().map(|b| format!("{:02x}", b)).collect();
                    Some(serde_json::json!({ key: hex }))
                },
            };
            let text = match serde_json::to_string(&frame) {
                Ok(t) => t,
                Err(_) => continue,
            };
            let msg = Message::Text(text);
            // Non-blocking send to avoid stalling the noise task.
            // If the channel is full (write path congested), skip this
            // noise cycle — pong responses already serve as keepalive.
            match noise_tx.try_send(msg) {
                Ok(()) => {}
                Err(mpsc::error::TrySendError::Closed(_)) => {
                    break; // write forwarder exited, connection dead
                }
                Err(mpsc::error::TrySendError::Full(_)) => {
                    // Skip this noise frame rather than blocking.
                    // The write path is congested; pong keepalives
                    // will keep the connection alive.
                }
            }
        }
    });

    // Send initial info frame (includes secret for second-factor validation)
    let hostname = std::fs::read_to_string("/etc/hostname")
        .map(|s| s.trim().to_string())
        .unwrap_or_else(|_| std::env::var("HOSTNAME").unwrap_or_else(|_| "unknown".to_string()));

    let mut capabilities = detect_host_capabilities();
    if let Some(space) = docker_volume_space().await {
        capabilities["dockerVolumeAvailableMB"] = serde_json::json!(space);
    }
    let info_frame = WsFrame {
        msg_type: "info".to_string(),
        id: None,
        payload: Some(
            serde_json::to_value(InfoPayload {
                hostname,
                version: env!("CARGO_PKG_VERSION").to_string(),
                capabilities,
                secret: Some(secret.to_string()),
            })
            .unwrap(),
        ),
    };
    let info_text = serde_json::to_string(&info_frame).map_err(|e| e.to_string())?;
    ws_tx_hi
        .send(Message::Text(info_text))
        .await
        .map_err(|e| e.to_string())?;

    // Read messages with a 180 s timeout so a silently-broken TCP
    // connection (e.g. NAT gateway dropping state) doesn't cause the
    // agent to block forever.  The controller sends application-level
    // pings every ~30 s and noise every 45-120 s, so a 180 s gap means
    // the connection is truly dead.
    let mut loop_err: Option<String> = None;
    'main_loop: loop {
        let msg_result = tokio::select! {
            _ = &mut write_done_rx => {
                warn!("WebSocket write forwarder stopped, reconnecting");
                loop_err = Some("write forwarder stopped".to_string());
                break 'main_loop;
            }
            result = tokio::time::timeout(Duration::from_secs(180), read.next()) => {
                match result {
                    Ok(Some(result)) => result,
                    Ok(None) => break 'main_loop, // stream ended cleanly
                    Err(_elapsed) => {
                        warn!("WebSocket read timeout (180 s), connection may be dead, reconnecting");
                        loop_err = Some("read timeout".to_string());
                        break 'main_loop;
                    }
                }
            }
        };

        let msg = match msg_result {
            Ok(m) => m,
            Err(e) => {
                loop_err = Some(e.to_string());
                break 'main_loop;
            }
        };

        match msg {
            Message::Binary(data) => {
                handle_binary_frame(&data, &sessions).await;
            }
            Message::Text(text) => {
                // Guard against empty text frames (sent by older/buggy
                // controllers) which would produce a confusing "EOF while
                // parsing a value at line 1 column 0" error.
                if text.is_empty() {
                    warn!("received empty WS text frame, skipping");
                    continue;
                }
                let frame: WsFrameLocal = match serde_json::from_str(&text) {
                    Ok(f) => f,
                    Err(e) => {
                        warn!(error = %e, "failed to parse WS frame");
                        continue;
                    }
                };

                match frame.msg_type.as_str() {
                    "exec_req" => {
                        let req_id = frame.id.clone().unwrap_or_default();
                        let Some(request) = frame
                            .payload
                            .and_then(|p| serde_json::from_value::<ExecReqPayload>(p).ok())
                        else {
                            warn!("invalid exec_req payload");
                            continue;
                        };
                        let command_timeout = request.timeout();
                        let cmd = request.cmd;

                        info!(id = %req_id, "executing command from controller");

                        // Spawn command execution in a separate task so the read loop
                        // is never blocked by a slow or hanging command.
                        let ws_tx_hi_clone = ws_tx_hi.clone();
                        let permits = exec_permits.clone();
                        if req_id.is_empty() || exec_tasks.lock().await.contains_key(&req_id) {
                            continue;
                        }
                        let (cancel, mut cancelled) = watch::channel(false);
                        exec_tasks.lock().await.insert(req_id.clone(), cancel);
                        let tasks = exec_tasks.clone();
                        tokio::spawn(async move {
                            let task_id = req_id.clone();
                            let work = async move {
                                let _permit = match tokio::time::timeout(
                                    Duration::from_secs(10),
                                    permits.acquire_owned(),
                                )
                                .await
                                {
                                    Ok(Ok(permit)) => permit,
                                    _ => {
                                        let resp_payload = ExecRespPayload {
                                            stdout: String::new(),
                                            stderr: "agent exec concurrency limit exceeded"
                                                .to_string(),
                                            exit_code: -1,
                                        };
                                        let resp_frame = WsFrame {
                                            msg_type: "exec_resp".to_string(),
                                            id: Some(req_id.clone()),
                                            payload: Some(
                                                serde_json::to_value(resp_payload).unwrap(),
                                            ),
                                        };
                                        if let Ok(resp_text) = serde_json::to_string(&resp_frame) {
                                            let msg = Message::Text(resp_text);
                                            if ws_tx_hi_clone.try_send(msg.clone()).is_err() {
                                                let _ = tokio::time::timeout(
                                                    Duration::from_secs(5),
                                                    ws_tx_hi_clone.send(msg),
                                                )
                                                .await;
                                            }
                                        }
                                        return;
                                    }
                                };

                                let output = super::exec::execute_with_cancel(
                                    &cmd,
                                    Some(&mut cancelled),
                                    command_timeout,
                                )
                                .await;

                                let resp_payload = match output {
                                    Ok(out) => ExecRespPayload {
                                        stdout: String::from_utf8_lossy(&out.stdout).to_string(),
                                        stderr: String::from_utf8_lossy(&out.stderr).to_string(),
                                        exit_code: out.status.code().unwrap_or(-1),
                                    },
                                    Err(e) => ExecRespPayload {
                                        stdout: String::new(),
                                        stderr: e.to_string(),
                                        exit_code: -1,
                                    },
                                };

                                let resp_frame = WsFrame {
                                    msg_type: "exec_resp".to_string(),
                                    id: Some(req_id.clone()),
                                    payload: Some(serde_json::to_value(resp_payload).unwrap()),
                                };
                                let resp_text = serde_json::to_string(&resp_frame)
                                .unwrap_or_else(|e| format!(r#"{{"type":"exec_resp","id":"{}","payload":{{"stdout":"","stderr":"serialize error: {}","exit_code":-1}}}}"#, req_id, e));
                                // Non-blocking send for exec response:
                                // try_send first, fall back to short timeout.
                                let resp_msg = Message::Text(resp_text);
                                if ws_tx_hi_clone.try_send(resp_msg.clone()).is_err() {
                                    let _ = tokio::time::timeout(
                                        Duration::from_secs(10),
                                        ws_tx_hi_clone.send(resp_msg),
                                    )
                                    .await;
                                }
                            };
                            work.await;
                            tasks.lock().await.remove(&task_id);
                        });
                    }
                    "exec_cancel" => {
                        if let Some(id) = frame.id
                            && let Some(cancel) = exec_tasks.lock().await.get(&id)
                        {
                            cancel.send_replace(true);
                        }
                    }
                    "api_req" => {
                        let req_id = frame.id.clone().unwrap_or_default();
                        if req_id.is_empty() || api_tasks.lock().await.contains_key(&req_id) {
                            continue;
                        }
                        let request = frame.payload.and_then(|payload| {
                            serde_json::from_value::<ApiReqPayload>(payload).ok()
                        });
                        let router = api_router.clone();
                        let token = api_token.clone();
                        let tx = ws_tx_hi.clone();
                        let permits = api_permits.clone();
                        let (cancel, mut cancelled) = watch::channel(false);
                        api_tasks.lock().await.insert(req_id.clone(), cancel);
                        let tasks = api_tasks.clone();
                        tokio::spawn(async move {
                            let task_id = req_id.clone();
                            let work = async move {
                                let response = match request {
                                    Some(request) => match tokio::time::timeout(
                                        Duration::from_secs(10),
                                        permits.acquire_owned(),
                                    )
                                    .await
                                    {
                                        Ok(Ok(_permit)) => {
                                            dispatch_api_request(router, &token, request).await
                                        }
                                        _ => ApiRespPayload {
                                            status: 429,
                                            body: serde_json::json!({"error": "Agent API concurrency limit exceeded"}),
                                        },
                                    },
                                    None => ApiRespPayload {
                                        status: 400,
                                        body: serde_json::json!({"error": "invalid Agent API request"}),
                                    },
                                };
                                let frame = WsFrame {
                                    msg_type: "api_resp".to_string(),
                                    id: Some(req_id),
                                    payload: serde_json::to_value(response).ok(),
                                };
                                if let Ok(text) = serde_json::to_string(&frame) {
                                    let message = Message::Text(text);
                                    if tx.try_send(message.clone()).is_err() {
                                        let _ = tokio::time::timeout(
                                            Duration::from_secs(10),
                                            tx.send(message),
                                        )
                                        .await;
                                    }
                                }
                            };
                            tokio::select! {
                                biased;
                                _ = async {
                                    if !*cancelled.borrow_and_update() { let _ = cancelled.changed().await; }
                                } => {}
                                _ = work => {}
                            }
                            tasks.lock().await.remove(&task_id);
                        });
                    }
                    "api_cancel" => {
                        if let Some(id) = frame.id
                            && let Some(cancel) = api_tasks.lock().await.get(&id)
                        {
                            cancel.send_replace(true);
                        }
                    }
                    "ping" => {
                        // Spawn pong in a separate task so the jitter sleep never
                        // blocks the main read loop.  Blocking the loop here would
                        // delay processing of shell_data / tunnel frames for up to
                        // 500 ms every heartbeat cycle, making interactive SSH
                        // sessions noticeably laggy.
                        let pong_id = frame.id.clone();
                        let ws_tx_pong = ws_tx_hi.clone();
                        tokio::spawn(async move {
                            // Anti-DPI: random jitter before pong
                            let jitter_ms = rand::random::<u64>() % 500;
                            if jitter_ms > 0 {
                                tokio::time::sleep(Duration::from_millis(jitter_ms)).await;
                            }
                            // Add small random noise to pong payload (0-16 bytes)
                            let noise_len = (rand::random::<u8>() % 17) as usize;
                            let noise: Vec<u8> =
                                (0..noise_len).map(|_| rand::random::<u8>()).collect();
                            let pong = WsFrame {
                                msg_type: "pong".to_string(),
                                id: pong_id,
                                payload: if noise.is_empty() {
                                    None
                                } else {
                                    let hex: String =
                                        noise.iter().map(|b| format!("{:02x}", b)).collect();
                                    Some(serde_json::json!({ "n": hex }))
                                },
                            };
                            let pong_text = match serde_json::to_string(&pong) {
                                Ok(t) => t,
                                Err(e) => {
                                    warn!(error = %e, "failed to serialize pong frame");
                                    return;
                                }
                            };
                            let pong_msg = Message::Text(pong_text);
                            // Non-blocking try_send; fall back to a short timeout.
                            // Failures here are non-fatal: if the write channel is
                            // closed, the main loop will detect it on the next frame.
                            if ws_tx_pong.try_send(pong_msg.clone()).is_err() {
                                let _ = tokio::time::timeout(
                                    Duration::from_secs(5),
                                    ws_tx_pong.send(pong_msg),
                                )
                                .await;
                            }
                        });
                    }
                    "tunnel_open" => {
                        if let Some(payload_val) = frame.payload {
                            let hi_clone = ws_tx_hi.clone();
                            let lo_clone = ws_tx_lo.clone();
                            let sess_clone = sessions.clone();
                            let permit = tunnel_permits.clone().try_acquire_owned().ok();
                            handle_tunnel_open(payload_val, hi_clone, lo_clone, sess_clone, permit)
                                .await;
                        }
                    }
                    "tunnel_close" => {
                        if let Some(payload_val) = frame.payload {
                            handle_tunnel_close(payload_val, &sessions).await;
                        }
                    }
                    "tunnel_eof" => {
                        if let Some(payload) = frame.payload {
                            handle_tunnel_eof(payload, &sessions).await;
                        }
                    }
                    "tunnel_keepalive" => {
                        if let Some(payload_val) = frame.payload {
                            handle_tunnel_keepalive(payload_val, &sessions).await;
                        }
                    }
                    "shell_open" | "shell_exec" => {
                        let req_id = frame.id.clone().unwrap_or_default();
                        // Duplicate opens must not close an existing session.
                        if req_id.is_empty() || shell_sessions.lock().await.contains_key(&req_id) {
                            continue;
                        }
                        let payload = frame.payload.unwrap_or_default();
                        let command = if frame.msg_type == "shell_exec" {
                            match payload
                                .get("command")
                                .and_then(|v| v.as_str())
                                .filter(|s| !s.trim().is_empty())
                            {
                                Some(command) => Some(command.to_owned()),
                                None => continue,
                            }
                        } else {
                            None
                        };
                        let ws_tx_hi_clone = ws_tx_hi.clone();
                        let shell_sessions_clone = shell_sessions.clone();
                        let permits = shell_permits.clone();
                        // PTY setup only: register before reading the next frame.
                        // The long-lived IO tasks are spawned by open_shell_session.
                        {
                            let permit = match permits.try_acquire_owned() {
                                Ok(p) => p,
                                Err(_) => {
                                    warn!("shell permit exhausted, dropping shell_open frame");
                                    // Notify the controller that this shell session cannot be opened,
                                    // so it can close its side immediately rather than hanging.
                                    let close_frame = WsFrame {
                                        msg_type: "shell_close".to_string(),
                                        id: Some(req_id),
                                        payload: Some(
                                            serde_json::json!({ "reason": "shell permit exhausted" }),
                                        ),
                                    };
                                    if let Ok(text) = serde_json::to_string(&close_frame) {
                                        let msg = Message::Text(text);
                                        if ws_tx_hi_clone.try_send(msg.clone()).is_err() {
                                            let _ = tokio::time::timeout(
                                                Duration::from_secs(5),
                                                ws_tx_hi_clone.send(msg),
                                            )
                                            .await;
                                        }
                                    }
                                    continue;
                                }
                            };
                            if let Err(err) = open_shell_session(
                                req_id.clone(),
                                payload,
                                ws_tx_hi_clone.clone(),
                                shell_sessions_clone,
                                Arc::new(permit),
                                command,
                            )
                            .await
                            {
                                warn!(error = %err, "failed to open shell session");
                                // Tell the controller immediately. Otherwise StartShell() has already
                                // returned successfully and the browser terminal waits forever.
                                let close_frame = WsFrame {
                                    msg_type: "shell_close".to_string(),
                                    id: Some(req_id),
                                    payload: Some(
                                        serde_json::json!({ "reason": format!("failed to open shell session: {}", err) }),
                                    ),
                                };
                                if let Ok(text) = serde_json::to_string(&close_frame) {
                                    let msg = Message::Text(text);
                                    if ws_tx_hi_clone.try_send(msg.clone()).is_err() {
                                        let _ = tokio::time::timeout(
                                            Duration::from_secs(5),
                                            ws_tx_hi_clone.send(msg),
                                        )
                                        .await;
                                    }
                                }
                            }
                        }
                    }
                    "shell_data" => {
                        let req_id = frame.id.clone().unwrap_or_default();
                        if let Some(payload_val) = frame.payload
                            && let Ok(payload) =
                                serde_json::from_value::<ShellDataPayload>(payload_val)
                        {
                            // Send data to the session's dedicated stdin writer task.
                            // The channel preserves FIFO order, so stdin bytes always
                            // arrive in the same order as WebSocket frames — unlike
                            // spawning a new task per frame which allows out-of-order writes.
                            let data = payload.data.into_bytes();
                            let handle = shell_sessions.lock().await.get(&req_id).cloned();
                            if let Some(handle) = handle {
                                // Never reorder/drop input and keep the shell alive:
                                // overload terminates only this session.
                                if handle.stdin_tx.try_send(data).is_err() {
                                    handle.cancel();
                                }
                            }
                        }
                    }
                    "shell_resize" => {
                        let req_id = frame.id.clone().unwrap_or_default();
                        if let Some(payload_val) = frame.payload
                            && let Ok(payload) =
                                serde_json::from_value::<ShellResizePayload>(payload_val)
                            && let Some(handle) = shell_sessions.lock().await.get(&req_id).cloned()
                        {
                            let cols = payload.cols.unwrap_or(80);
                            let rows = payload.rows.unwrap_or(24);
                            pty_resize(handle.master.as_raw_fd(), handle.child_pid, cols, rows);
                        }
                    }
                    "shell_close" => {
                        let req_id = frame.id.clone().unwrap_or_default();
                        // Remove session first (prevents child-wait task from sending a duplicate shell_close).
                        if let Some(handle) = shell_sessions.lock().await.remove(&req_id) {
                            handle.cancel();
                        }
                    }
                    "nop" => {
                        // Anti-DPI noise frame — silently discarded.
                        // Contains random-length payload from controller.
                    }
                    "fm_list" => {
                        let id = frame.id;
                        let payload = frame.payload;
                        let tx = ws_tx_hi.clone();
                        tokio::spawn(async move {
                            crate::fm::handle_fm_list(id, payload, tx).await;
                        });
                    }
                    "fm_download" => {
                        let id = frame.id;
                        let payload = frame.payload;
                        let tx = ws_tx_hi.clone();
                        tokio::spawn(async move {
                            crate::fm::handle_fm_download(id, payload, tx).await;
                        });
                    }
                    "fm_upload" => {
                        let id = frame.id;
                        let payload = frame.payload;
                        let tx = ws_tx_hi.clone();
                        tokio::spawn(async move {
                            crate::fm::handle_fm_upload(id, payload, tx).await;
                        });
                    }
                    "fm_delete" => {
                        let id = frame.id;
                        let payload = frame.payload;
                        let tx = ws_tx_hi.clone();
                        tokio::spawn(async move {
                            crate::fm::handle_fm_delete(id, payload, tx).await;
                        });
                    }
                    "fm_mkdir" => {
                        let id = frame.id;
                        let payload = frame.payload;
                        let tx = ws_tx_hi.clone();
                        tokio::spawn(async move {
                            crate::fm::handle_fm_mkdir(id, payload, tx).await;
                        });
                    }
                    other => {
                        info!(msg_type = %other, "received unhandled frame type");
                    }
                }
            }
            Message::Close(_) => {
                info!("received close frame from controller");
                break 'main_loop;
            }
            Message::Ping(data) => {
                // Protocol-level pong: non-blocking send to avoid deadlock.
                let pong_msg = Message::Pong(data.clone());
                if ws_tx_hi.try_send(pong_msg).is_err() {
                    // Channel closed or full — spawn a one-shot task with
                    // a short timeout so the read loop stays unblocked.
                    let tx = ws_tx_hi.clone();
                    tokio::spawn(async move {
                        let _ = tokio::time::timeout(
                            Duration::from_secs(5),
                            tx.send(Message::Pong(data)),
                        )
                        .await;
                    });
                }
            }
            _ => {}
        }
    } // end 'main_loop

    // Cleanup: drop all active tunnel senders so local TCP write halves close
    // promptly after WebSocket disconnect/reconnect instead of waiting for the
    // next controller data frame.
    {
        let mut tunnel_sessions = sessions.lock().await;
        for (_, session) in tunnel_sessions.drain() {
            session.cancel();
        }
    }

    // Cleanup: kill all active shell sessions to prevent orphan processes
    // after WebSocket disconnect or reconnect.
    {
        let mut sessions_guard = shell_sessions.lock().await;
        for (_, handle) in sessions_guard.drain() {
            handle.cancel();
            // Dropping handle closes stdin_tx (writer task exits) and
            // decrements master Arc (reader task gets EIO and exits).
        }
    }

    for (_, cancel) in exec_tasks.lock().await.drain() {
        cancel.send_replace(true);
    }
    for (_, cancel) in api_tasks.lock().await.drain() {
        cancel.send_replace(true);
    }
    noise_task.abort();
    write_task.abort();
    let _ = noise_task.await;
    let _ = write_task.await;
    match loop_err {
        Some(e) => Err(e),
        None => Ok(()),
    }
}

fn allowed_api_request(method: &Method, path: &str) -> bool {
    matches!(
        (method.as_str(), path),
        ("GET", "/api/v1/egress/capabilities")
            | ("POST", "/api/v1/egress/dependencies/ensure")
            | ("GET", "/api/v1/egress/profiles")
            | ("PUT", "/api/v1/egress/profiles")
            | ("DELETE", "/api/v1/egress/profiles")
            | ("GET", "/api/v1/egress/bindings")
            | ("PUT", "/api/v1/egress/bindings")
            | ("DELETE", "/api/v1/egress/bindings")
            | ("PUT", "/api/v1/egress/state")
            | ("POST", "/api/v1/egress/reconcile")
            | ("GET", "/api/v1/domain-proxy")
            | ("POST", "/api/v1/domain-proxy")
            | ("DELETE", "/api/v1/domain-proxy")
    )
}

async fn dispatch_api_request(
    router: Router,
    token: &str,
    request: ApiReqPayload,
) -> ApiRespPayload {
    let method = match Method::from_bytes(request.method.as_bytes()) {
        Ok(method) if allowed_api_request(&method, &request.path) => method,
        _ => {
            return ApiRespPayload {
                status: 403,
                body: serde_json::json!({"error": "Agent API route is not allowed"}),
            };
        }
    };
    let body = match request.body {
        Some(body) => match serde_json::to_vec(&body) {
            Ok(body) if body.len() <= 1024 * 1024 => body,
            Ok(_) => {
                return ApiRespPayload {
                    status: 413,
                    body: serde_json::json!({"error": "Agent API request body is too large"}),
                };
            }
            Err(_) => {
                return ApiRespPayload {
                    status: 400,
                    body: serde_json::json!({"error": "invalid Agent API request body"}),
                };
            }
        },
        None => Vec::new(),
    };
    let request = match Request::builder()
        .method(method)
        .uri(request.path)
        .header(header::CONTENT_TYPE, "application/json")
        .header("x-token", token)
        .body(Body::from(body))
    {
        Ok(request) => request,
        Err(_) => {
            return ApiRespPayload {
                status: 400,
                body: serde_json::json!({"error": "invalid Agent API request"}),
            };
        }
    };
    let response = match router.oneshot(request).await {
        Ok(response) => response,
        Err(error) => match error {},
    };
    let status = response.status().as_u16();
    let body = match to_bytes(response.into_body(), 4 * 1024 * 1024).await {
        Ok(bytes) if bytes.is_empty() => serde_json::Value::Null,
        Ok(bytes) => serde_json::from_slice(&bytes)
            .unwrap_or_else(|_| serde_json::json!({"error": "Agent API returned invalid JSON"})),
        Err(_) => serde_json::json!({"error": "Agent API response body is too large"}),
    };
    ApiRespPayload { status, body }
}

#[cfg(test)]
mod lifecycle_tests {
    use super::*;
    use tokio_tungstenite::{WebSocketStream, tungstenite::protocol::Role};

    #[test]
    fn docker_disk_uses_an_absolute_daemon_path() {
        for bad in [
            "",
            "relative",
            "/tmp\n/invalid",
            "/nonexistent-ocv-docker-dir",
        ] {
            assert_eq!(docker_free_mb(bad), None);
        }
        assert!(docker_free_mb("/tmp\n").is_some());
    }

    #[test]
    fn compatibility_probe_distinguishes_unknown_and_unavailable() {
        let frame = detect_host_capabilities();
        let reported = frame.get("ashmemCompat").expect("capability field");
        assert!(reported.is_boolean() || reported.is_null());
        #[cfg(not(target_os = "linux"))]
        assert!(reported.is_null());
        #[cfg(target_os = "linux")]
        if std::path::Path::new("/dev/ashmem").exists() {
            assert_eq!(reported.as_bool(), Some(true));
        }
    }

    #[test]
    fn arm32_requires_an_unambiguous_kernel_response() {
        assert_eq!(arm32_probe_result(true, "armv8l\n", ""), Some(true));
        assert_eq!(arm32_probe_result(true, "aarch64", ""), None);
        assert_eq!(
            arm32_probe_result(
                false,
                "",
                "setarch: failed to set personality to linux32: Invalid argument"
            ),
            Some(false)
        );
        assert_eq!(
            arm32_probe_result(false, "", "personality: Operation not permitted"),
            None
        );
        assert_eq!(arm32_el0("amd64"), None);
    }

    #[test]
    fn binder_requires_per_guest_filesystem() {
        let disabled = "# CONFIG_ANDROID_BINDERFS is not set\n";
        assert!(!binderfs_available(false, false, true, disabled));
        assert!(!binderfs_available(false, true, true, ""));
        assert!(!binderfs_available(false, false, false, ""));
        assert!(binderfs_available(
            false,
            false,
            true,
            "CONFIG_ANDROID_BINDERFS=y"
        ));
        assert!(binderfs_available(false, false, true, ""));
        assert!(binderfs_available(true, true, false, disabled));
    }

    #[test]
    fn domain_proxy_routes_use_typed_websocket_api() {
        assert!(allowed_api_request(&Method::GET, "/api/v1/domain-proxy"));
        assert!(allowed_api_request(&Method::POST, "/api/v1/domain-proxy"));
        assert!(allowed_api_request(&Method::DELETE, "/api/v1/domain-proxy"));
        assert!(!allowed_api_request(&Method::PUT, "/api/v1/domain-proxy"));
        assert!(!allowed_api_request(&Method::POST, "/api/v1/shell"));
    }

    #[test]
    fn admission_limits_are_owned_by_each_connection() {
        let first = new_connection_limits();
        let second = new_connection_limits();
        let first_permits = (0..10)
            .map(|_| first.exec.clone().try_acquire_owned().unwrap())
            .collect::<Vec<_>>();
        assert!(first.exec.clone().try_acquire_owned().is_err());
        assert!(second.exec.clone().try_acquire_owned().is_ok());
        drop(first_permits);

        let first_shells = (0..5)
            .map(|_| first.shell.clone().try_acquire_owned().unwrap())
            .collect::<Vec<_>>();
        assert!(first.shell.clone().try_acquire_owned().is_err());
        assert!(second.shell.clone().try_acquire_owned().is_ok());
        drop(first_shells);
    }

    #[tokio::test]
    async fn failed_container_start_never_falls_back_to_host_and_other_sessions_work() {
        let (agent_io, control_io) = tokio::io::duplex(65536);
        let agent_ws = WebSocketStream::from_raw_socket(agent_io, Role::Client, None).await;
        let mut control = WebSocketStream::from_raw_socket(control_io, Role::Server, None).await;
        let task = tokio::spawn(handle_connection(
            agent_ws,
            "test",
            Router::new(),
            "test".into(),
        ));
        for frame in [
            serde_json::json!({"type":"shell_exec","id":"a","payload":{"command":"false"}}),
            serde_json::json!({"type":"shell_data","id":"a","payload":{"data":"printf 'HOST_%s' ESCAPED\n"}}),
            serde_json::json!({"type":"shell_exec","id":"b","payload":{"command":"cat"}}),
            serde_json::json!({"type":"shell_data","id":"b","payload":{"data":"SESSION_B_ALIVE\n"}}),
            serde_json::json!({"type":"exec_req","id":"command","payload":{"command":"printf COMMAND_ALIVE"}}),
        ] {
            control
                .send(Message::Text(frame.to_string()))
                .await
                .unwrap();
        }
        // Keep the requests queued during startup, but measure session
        // progress only after the agent sends its initial info frame. The
        // optional Docker disk probe alone can spend three seconds here.
        let initial = tokio::time::timeout(Duration::from_secs(10), control.next())
            .await
            .expect("agent did not complete capability discovery")
            .expect("connection closed before info")
            .expect("failed to receive initial info");
        let Message::Text(initial) = initial else {
            panic!("expected an initial text frame");
        };
        let info: serde_json::Value = serde_json::from_str(&initial).unwrap();
        assert_eq!(info["type"], "info");
        assert!(info["payload"]["capabilities"].is_object());
        let observed = tokio::time::timeout(Duration::from_secs(3), async {
            let (mut a_closed, mut b_alive, mut command_alive) = (false, false, false);
            while let Some(Ok(Message::Text(text))) = control.next().await {
                let frame: serde_json::Value = serde_json::from_str(&text).unwrap();
                let output = frame["payload"]["data"].as_str().unwrap_or("");
                assert!(
                    !output.contains("HOST_ESCAPED"),
                    "tenant input escaped into host shell"
                );
                if frame["id"] == "a" && frame["type"] == "shell_close" {
                    a_closed = true;
                }
                if frame["id"] == "b" && output.contains("SESSION_B_ALIVE") {
                    b_alive = true;
                }
                if frame["id"] == "command" && frame["payload"]["stdout"] == "COMMAND_ALIVE" {
                    command_alive = true;
                }
                if a_closed && b_alive && command_alive {
                    return;
                }
            }
            panic!("connection closed before independent work completed");
        })
        .await;
        control.send(Message::Close(None)).await.unwrap();
        tokio::time::timeout(Duration::from_secs(2), task)
            .await
            .unwrap()
            .unwrap()
            .unwrap();
        observed.expect("independent work did not complete after info");
    }
}
