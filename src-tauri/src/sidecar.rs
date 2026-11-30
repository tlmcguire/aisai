use std::{
    env,
    io::{BufRead, BufReader},
    net::SocketAddr,
    path::PathBuf,
    process::{Child, Command, Stdio},
    sync::{mpsc, Mutex},
    thread,
    time::Duration,
};

use serde::{Deserialize, Serialize};
use serde_json::Value;
use tauri::{AppHandle, Emitter, Manager};

pub struct Backend {
    pub client: reqwest::Client,
    pub origin: String,
    pub token: String,
    pub offline: bool,
}

#[derive(Clone, Serialize)]
pub struct Status {
    state: &'static str,
    mode: &'static str,
    message: &'static str,
    version: Option<String>,
    offline: bool,
}

impl Status {
    pub const STARTING: Self = Self {
        state: "starting",
        mode: "mock",
        message: "Starting the AISAI backend",
        version: None,
        offline: false,
    };

    fn mock(message: &'static str) -> Self {
        Self {
            state: "mock",
            mode: "mock",
            message,
            version: None,
            offline: false,
        }
    }

    fn ready(version: String, offline: bool) -> Self {
        Self {
            state: "ready",
            mode: "live",
            message: if offline {
                "AISAI backend connected in offline mode"
            } else {
                "AISAI backend connected"
            },
            version: Some(version),
            offline,
        }
    }
}

#[derive(Default)]
pub struct Sidecar {
    pub backend: Mutex<Option<Backend>>,
    child: Mutex<Option<Child>>,
}

#[derive(Deserialize)]
struct Listening {
    #[serde(rename = "type")]
    kind: String,
    transport: String,
    address: String,
    version: String,
    #[serde(default)]
    offline: bool,
}

fn executable() -> Option<PathBuf> {
    let name = if cfg!(windows) {
        "aisai-server.exe"
    } else {
        "aisai-server"
    };
    env::var_os("AISAI_SERVER_BIN")
        .map(PathBuf::from)
        .into_iter()
        .chain(
            env::current_exe()
                .ok()
                .and_then(|path| Some(path.parent()?.join(name))),
        )
        .chain(cfg!(debug_assertions).then(|| {
            PathBuf::from(env!("CARGO_MANIFEST_DIR"))
                .join("..")
                .join("bin")
                .join(name)
        }))
        .find(|path| path.is_file())
}

fn connection(listening: &Listening, token: String) -> Option<Backend> {
    if listening.kind != "listening" {
        return None;
    }
    let mut builder = reqwest::Client::builder()
        .no_proxy()
        .redirect(reqwest::redirect::Policy::none())
        .timeout(Duration::from_secs(120));
    let origin = match listening.transport.as_str() {
        #[cfg(unix)]
        "unix" if std::path::Path::new(&listening.address).is_absolute() => {
            builder = builder.unix_socket(listening.address.as_str());
            "http://localhost".into()
        }
        "tcp" => {
            let addr: SocketAddr = listening.address.parse().ok()?;
            if !addr.ip().is_loopback() {
                return None;
            }
            format!("http://{addr}")
        }
        _ => return None,
    };
    Some(Backend {
        client: builder.build().ok()?,
        origin,
        token,
        offline: listening.offline,
    })
}

pub fn allows_external_network(app: &AppHandle) -> bool {
    app.state::<Sidecar>()
        .backend
        .lock()
        .unwrap()
        .as_ref()
        .is_some_and(|backend| !backend.offline)
}

fn publish(app: &AppHandle, next: Status) {
    *app.state::<Mutex<Status>>().lock().unwrap() = next.clone();
    let _ = app.emit_to("main", "aisai://status", next);
}

pub fn start(app: AppHandle) {
    let Some(executable) = executable() else {
        publish(&app, Status::mock("AISAI backend binary is missing"));
        return;
    };
    #[cfg(unix)]
    let socket_dir = tempfile::Builder::new()
        .prefix("aisai-")
        .tempdir_in("/tmp")
        .ok();
    #[cfg(unix)]
    let socket = socket_dir
        .as_ref()
        .map(|dir| dir.path().join("server.sock"));

    let token = uuid::Uuid::new_v4().simple().to_string();
    let mut command = Command::new(executable);
    command
        .args(["--exit-with-parent", "--desktop-events"])
        .env("AISAI_DESKTOP_TOKEN", &token)
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::inherit());
    #[cfg(unix)]
    if let Some(socket) = &socket {
        command.arg("--socket").arg(socket);
    }
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        command.creation_flags(0x08000000);
    }
    crate::secrets::configure_child(&app, &mut command);

    let Ok(mut child) = command.spawn() else {
        publish(&app, Status::mock("Could not launch the AISAI backend"));
        return;
    };
    let output = child.stdout.take().expect("piped sidecar stdout");
    let sidecar = app.state::<Sidecar>();
    *sidecar.child.lock().unwrap() = Some(child);
    let (started, handshake) = mpsc::sync_channel(1);
    let reader_app = app.clone();
    let reader = thread::spawn(move || {
        let mut lines = BufReader::new(output).lines();
        let listening = lines
            .next()
            .and_then(Result::ok)
            .and_then(|line| serde_json::from_str::<Listening>(&line).ok());
        if started.send(listening).is_err() {
            return;
        }
        for line in lines.map_while(Result::ok) {
            if let Ok(event) = serde_json::from_str::<Value>(&line) {
                let _ = reader_app.emit_to("main", "aisai://event", event);
            }
        }
    });
    let live = handshake
        .recv_timeout(Duration::from_secs(15))
        .ok()
        .flatten()
        .and_then(|line| Some((connection(&line, token)?, line.version)));
    if let Some((backend, version)) = live {
        let offline = backend.offline;
        *sidecar.backend.lock().unwrap() = Some(backend);
        publish(&app, Status::ready(version, offline));
        #[cfg(debug_assertions)]
        eprintln!("AISAI development sidecar ready");
        let _ = reader.join();
        *sidecar.backend.lock().unwrap() = None;
        publish(&app, Status::mock("The AISAI backend stopped"));
    } else {
        publish(
            &app,
            Status::mock("The AISAI backend did not report a usable address"),
        );
    }
    stop(&app);
}

pub fn stop(app: &AppHandle) {
    if let Some(mut child) = app.state::<Sidecar>().child.lock().unwrap().take() {
        // Closing stdin lets the Go server shut down its child processes.
        drop(child.stdin.take());
        for _ in 0..30 {
            if let Ok(Some(_)) = child.try_wait() {
                return;
            }
            thread::sleep(Duration::from_millis(50));
        }
        let _ = child.kill();
        let _ = child.wait();
    }
}
