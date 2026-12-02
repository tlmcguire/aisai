use std::{fs, path::PathBuf, process::Command};

use tauri::{AppHandle, Manager};

fn valid_kind(kind: &str) -> bool {
    let mut bytes = kind.bytes();
    (2..=24).contains(&kind.len())
        && bytes.next().is_some_and(|b| b.is_ascii_lowercase())
        && bytes.all(|b| b.is_ascii_lowercase() || b.is_ascii_digit())
}

fn entry(app: &AppHandle, kind: &str) -> Option<keyring::Entry> {
    valid_kind(kind)
        .then(|| keyring::Entry::new(&app.config().identifier, kind).ok())
        .flatten()
}

pub fn read(app: &AppHandle, kind: &str) -> Option<String> {
    entry(app, kind)?.get_password().ok()
}

fn metadata_file(app: &AppHandle, name: &str) -> Option<PathBuf> {
    Some(
        app.path()
            .app_data_dir()
            .ok()?
            .join("credentials")
            .join(name),
    )
}

fn write_metadata(app: &AppHandle, name: &str, value: &str) {
    if let Some(file) = metadata_file(app, name) {
        if file
            .parent()
            .is_some_and(|dir| fs::create_dir_all(dir).is_ok())
        {
            let _ = fs::write(file, value);
        }
    }
}

pub fn save(app: &AppHandle, kind: &str, key: &str) {
    if entry(app, kind).is_some_and(|entry| entry.set_password(key).is_ok()) {
        write_metadata(app, kind, "");
    }
}

pub fn set_active(app: &AppHandle, kind: &str) {
    if valid_kind(kind) && kind != "nvd" {
        write_metadata(app, "active-provider", kind);
    }
}

pub fn configure_child(app: &AppHandle, command: &mut Command) {
    let active =
        metadata_file(app, "active-provider").and_then(|file| fs::read_to_string(file).ok());
    let inject = |command: &mut Command, kind: &str, env: &str| {
        if valid_kind(kind)
            && std::env::var_os(env).is_none()
            && metadata_file(app, kind).is_some_and(|file| file.is_file())
        {
            if let Some(key) = read(app, kind) {
                command.env(env, key);
            }
        }
    };
    if let Some(kind) = active.filter(|kind| kind != "nvd") {
        inject(command, &kind, "AISAI_BYOK_API_KEY");
    }
    inject(command, "nvd", "AISAI_NVD_API_KEY");
}

#[tauri::command]
pub async fn aisai_secret_has(app: AppHandle, kind: String) -> serde_json::Value {
    tauri::async_runtime::spawn_blocking(move || {
        let Some(entry) = entry(&app, &kind) else {
            return serde_json::json!({"saved": false, "available": false});
        };
        let status = entry.get_password();
        serde_json::json!({
            "saved": status.is_ok(),
            "available": status.is_ok() || matches!(status, Err(keyring::Error::NoEntry)),
        })
    })
    .await
    .unwrap_or(serde_json::Value::Null)
}

#[tauri::command]
pub async fn aisai_secret_forget(app: AppHandle, kind: String) {
    let _ = tauri::async_runtime::spawn_blocking(move || {
        if let Some(entry) = entry(&app, &kind) {
            if matches!(
                entry.delete_credential(),
                Ok(()) | Err(keyring::Error::NoEntry)
            ) {
                if let Some(file) = metadata_file(&app, &kind) {
                    let _ = fs::remove_file(file);
                }
            }
        }
    })
    .await;
}
