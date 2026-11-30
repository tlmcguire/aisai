use std::time::Duration;

use serde_json::{json, Value};
use tauri::{AppHandle, Emitter, Manager};
use tauri_plugin_updater::{Update, UpdaterExt};
use tokio::sync::Mutex;

const RELEASES: &str = "https://github.com/tlmcguire/aisai/releases/latest";

#[derive(Default)]
pub struct Updater(Mutex<Option<(Update, Vec<u8>)>>);

fn status(app: &AppHandle, value: Value) {
    let _ = app.emit_to("main", "aisai://update", value);
}

async fn prepare(
    app: &AppHandle,
    key: &str,
) -> Result<Option<(Update, Vec<u8>)>, tauri_plugin_updater::Error> {
    let feed = std::env::var("AISAI_UPDATE_FEED_URL")
        .unwrap_or_else(|_| format!("{RELEASES}/download/latest.json"));
    let updater = app
        .updater_builder()
        .pubkey(key)
        .endpoints(vec![tauri::Url::parse(&feed)?])?
        .timeout(Duration::from_secs(180))
        .build()?;
    let Some(update) = updater.check().await? else {
        return Ok(None);
    };
    let version = update.version.clone();
    status(app, json!({"state": "available", "version": version}));
    let mut downloaded = 0usize;
    let mut last_percent = None;
    let bytes = update
        .download(
            |chunk, total| {
                downloaded += chunk;
                let percent = total
                    .filter(|size| *size > 0)
                    .map(|size| (downloaded as f64 * 100.0 / size as f64).min(100.0) as u8);
                if downloaded == chunk || percent != last_percent {
                    status(
                        app,
                        json!({"state":"downloading", "version": version, "percent": percent}),
                    );
                    last_percent = percent;
                }
            },
            || {},
        )
        .await?;
    Ok(Some((update, bytes)))
}

#[tauri::command]
pub async fn aisai_update_check(app: AppHandle) {
    if !crate::sidecar::allows_external_network(&app) {
        status(&app, json!({"state": "idle"}));
        return;
    }
    let updater = app.state::<Updater>();
    let Some(mut pending) = updater.0.try_lock().ok() else {
        return;
    };
    let Some(key) = option_env!("AISAI_TAURI_UPDATE_PUBLIC_KEY").filter(|key| !key.is_empty())
    else {
        status(&app, json!({"state": "manual", "url": RELEASES}));
        return;
    };
    if let Some((update, _)) = pending.as_ref() {
        status(&app, json!({"state":"ready", "version": update.version}));
        return;
    }
    status(&app, json!({"state": "checking"}));
    match prepare(&app, key).await {
        Ok(Some((update, bytes))) => {
            status(&app, json!({"state":"ready", "version": update.version}));
            *pending = Some((update, bytes));
        }
        Ok(None) => status(&app, json!({"state": "idle"})),
        Err(_) => status(
            &app,
            json!({"state": "error", "message": "Could not verify or download the desktop update."}),
        ),
    }
}

#[tauri::command]
pub async fn aisai_update_install(app: AppHandle) {
    let updater = app.state::<Updater>();
    let Ok(mut pending) = updater.0.try_lock() else {
        return;
    };
    if let Some((update, bytes)) = pending.take() {
        let installed = tauri::async_runtime::spawn_blocking(move || update.install(bytes)).await;
        if matches!(installed, Ok(Ok(()))) {
            app.restart();
        }
        status(
            &app,
            json!({"state": "error", "message": "Could not install the desktop update."}),
        );
    }
}

pub fn start(app: AppHandle) {
    if option_env!("AISAI_TAURI_UPDATE_PUBLIC_KEY")
        .filter(|key| !key.is_empty())
        .is_none()
    {
        return;
    }
    tauri::async_runtime::spawn(async move {
        tokio::time::sleep(Duration::from_secs(15)).await;
        loop {
            aisai_update_check(app.clone()).await;
            tokio::time::sleep(Duration::from_secs(6 * 60 * 60)).await;
        }
    });
}
