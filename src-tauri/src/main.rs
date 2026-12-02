#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

mod http_proxy;
mod menu;
mod report;
mod secrets;
mod sidecar;
mod updater;

use std::{collections::HashMap, sync::Mutex};

use tauri::{
    webview::NewWindowResponse, AppHandle, DragDropEvent, Emitter, Manager, RunEvent, State,
    WebviewEvent, WebviewWindowBuilder,
};
use tauri_plugin_dialog::DialogExt;

use http_proxy::Folders;
use sidecar::{Sidecar, Status};

#[tauri::command]
fn aisai_status_get(status: State<'_, Mutex<Status>>) -> Status {
    status.lock().unwrap().clone()
}

#[tauri::command]
async fn aisai_folder_choose(app: AppHandle) -> Option<String> {
    let mut dialog = app
        .dialog()
        .file()
        .set_title("Choose a project folder to inspect");
    if let Some(window) = app.get_webview_window("main") {
        dialog = dialog.set_parent(&window);
    }
    let (send, picked) = tokio::sync::oneshot::channel();
    dialog.pick_folder(move |path| {
        let _ = send.send(path);
    });
    let path = picked.await.ok()??.into_path().ok()?;
    app.state::<Folders>()
        .approve(&path)?
        .into_os_string()
        .into_string()
        .ok()
}

#[tauri::command]
async fn aisai_open_external(app: AppHandle, url: String) -> Result<(), String> {
    if !sidecar::allows_external_network(&app) {
        return Err("Web links require a connected backend in online mode.".into());
    }
    let url = tauri::Url::parse(&url).map_err(|_| "Invalid web address.")?;
    if !matches!(url.scheme(), "https" | "http") || url.host().is_none() {
        return Err("Only HTTP and HTTPS links can be opened.".into());
    }
    tauri_plugin_opener::open_url(url.as_str(), None::<&str>)
        .map_err(|_| "Could not open the browser.".into())
}

fn app_navigation(url: &tauri::Url, development: Option<&tauri::Url>) -> bool {
    if !url.username().is_empty() || url.password().is_some() {
        return false;
    }
    let same_origin = |other: &tauri::Url| {
        url.scheme() == other.scheme()
            && url.host() == other.host()
            && url.port_or_known_default() == other.port_or_known_default()
    };
    development.is_some_and(same_origin)
        || matches!(
            (url.scheme(), url.host_str(), url.port()),
            ("tauri", Some("localhost"), None) | ("http", Some("tauri.localhost"), None)
        )
}

fn main() {
    let app = tauri::Builder::default()
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_updater::Builder::new().build())
        .manage(Sidecar::default())
        .manage(Folders::default())
        .manage(Mutex::new(Status::STARTING))
        .manage(report::Reports::default())
        .manage(updater::Updater::default())
        .register_uri_scheme_protocol("aisai-report", report::response)
        .invoke_handler(tauri::generate_handler![
            aisai_status_get,
            aisai_folder_choose,
            aisai_open_external,
            http_proxy::aisai_http,
            secrets::aisai_secret_has,
            secrets::aisai_secret_forget,
            menu::aisai_set_menu,
            report::aisai_print_report,
            updater::aisai_update_check,
            updater::aisai_update_install
        ])
        .setup(|app| {
            let development = if cfg!(feature = "custom-protocol") {
                None
            } else {
                app.config().build.dev_url.clone()
            };
            let window = WebviewWindowBuilder::from_config(app, &app.config().app.windows[0])?
                .on_navigation(move |url| app_navigation(url, development.as_ref()))
                .on_new_window(|_, _| NewWindowResponse::Deny);
            #[cfg(target_os = "macos")]
            let window = window
                .title_bar_style(tauri::TitleBarStyle::Overlay)
                .hidden_title(true);
            let window = window.build()?;
            let handle = app.handle().clone();
            window.on_webview_event(move |event| {
                if let WebviewEvent::DragDrop(DragDropEvent::Drop { paths, .. }) = event {
                    let folder = paths
                        .first()
                        .and_then(|path| handle.state::<Folders>().approve(path));
                    let _ = handle.emit_to("main", "aisai://folder-drop", folder);
                }
            });
            menu::build(app.handle(), &HashMap::new(), &HashMap::new())?;
            let handle = app.handle().clone();
            std::thread::spawn(move || sidecar::start(handle));
            Ok(())
        })
        .on_menu_event(|app, event| {
            let id = event.id().as_ref();
            if menu::COMMANDS.contains(&id) {
                let _ = app.emit_to("main", "aisai://menu", id);
            }
        })
        .build(tauri::generate_context!())
        .expect("could not start AISAI");
    app.run(|app, event| {
        if matches!(event, RunEvent::Exit) {
            sidecar::stop(app);
        }
    });
}
