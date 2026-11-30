use std::{
    collections::HashSet,
    path::{Path, PathBuf},
    sync::Mutex,
};

use reqwest::{header::CONTENT_TYPE, Method};
use serde_json::{json, Value};
use tauri::{AppHandle, State};

use crate::{secrets, sidecar::Sidecar};

const API: &[&str] = &[
    "/api/health",
    "/api/config",
    "/api/providers",
    "/api/models",
    "/api/packages",
    "/api/audits",
    "/api/advisories",
    "/api/chat",
    "/api/terminals",
    "/api/debug",
];

fn allowed_route(path: &str) -> Option<&str> {
    // Reject encoding and ambiguous separators in the route before reqwest
    // normalizes the URL. Query arguments may still contain encoded paths.
    let route = path.split('?').next()?;
    if route.contains(['%', '#', '\\'])
        || route.contains("..")
        || path.bytes().any(|b| b.is_ascii_control())
        || path.contains('#')
    {
        return None;
    }
    API.iter()
        .any(|prefix| {
            route == *prefix
                || route
                    .strip_prefix(prefix)
                    .is_some_and(|suffix| suffix.starts_with('/'))
        })
        .then_some(route)
}

#[derive(Default)]
pub struct Folders(Mutex<HashSet<PathBuf>>);

impl Folders {
    pub fn approve(&self, path: &Path) -> Option<PathBuf> {
        let folder = path.canonicalize().ok()?;
        if !folder.is_dir() {
            return None;
        }
        self.0.lock().unwrap().insert(folder.clone());
        Some(folder)
    }

    fn approved(&self, path: &str) -> Option<PathBuf> {
        let path = Path::new(path);
        if !path.is_absolute() {
            return None;
        }
        let folder = path.canonicalize().ok()?;
        self.0.lock().unwrap().contains(&folder).then_some(folder)
    }
}

fn failure(status: u16, code: &str, message: &str) -> Value {
    json!({
        "status": status, "ok": false, "body": {"error": {"code": code, "message": message}},
        "errorCode": code, "errorMessage": message
    })
}

#[tauri::command]
pub async fn aisai_http(
    app: AppHandle,
    sidecar: State<'_, Sidecar>,
    folders: State<'_, Folders>,
    method: String,
    path: String,
    mut body: Option<Value>,
) -> Result<Value, ()> {
    let Some(route) = allowed_route(&path) else {
        return Ok(failure(
            403,
            "forbidden",
            "This API path is unavailable to the renderer.",
        ));
    };
    let method = match method.as_str() {
        "GET" => Method::GET,
        "POST" => Method::POST,
        "PUT" => Method::PUT,
        "PATCH" => Method::PATCH,
        "DELETE" => Method::DELETE,
        _ => {
            return Ok(failure(
                403,
                "forbidden",
                "This HTTP method is unavailable to the renderer.",
            ))
        }
    };
    if method == Method::POST && route.trim_end_matches('/') == "/api/audits" {
        if let Some(payload) = body.as_mut() {
            if let Some(path) = payload
                .get("path")
                .filter(|v| !v.is_null() && v.as_str() != Some(""))
            {
                let Some(folder) = path.as_str().and_then(|path| folders.approved(path)) else {
                    return Ok(failure(
                        403,
                        "forbidden",
                        "Choose the folder with the folder picker, or drop it on the window.",
                    ));
                };
                payload["path"] = json!(folder);
            }
        }
    }
    let request = {
        let backend = sidecar.backend.lock().unwrap();
        let Some(backend) = backend.as_ref() else {
            return Ok(failure(
                503,
                "upstream_unavailable",
                "The AISAI backend is not connected.",
            ));
        };
        backend
            .client
            .request(method.clone(), format!("{}{path}", backend.origin))
            .bearer_auth(&backend.token)
    };
    let provider =
        method == Method::POST && matches!(route, "/api/providers" | "/api/providers/test");
    let kind = provider
        .then(|| body.as_ref()?.get("kind")?.as_str().map(str::to_owned))
        .flatten();
    let typed = body
        .as_ref()
        .and_then(|v| v.get("apiKey"))
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|key| !key.is_empty())
        .map(str::to_owned);
    if typed.is_none() {
        if let Some(kind) = kind.clone() {
            let credentials_app = app.clone();
            if let Ok(Some(key)) =
                tauri::async_runtime::spawn_blocking(move || secrets::read(&credentials_app, &kind))
                    .await
            {
                if let Some(payload) = body.as_mut() {
                    payload["apiKey"] = json!(key);
                }
            }
        }
    }
    let request = if let Some(body) = body {
        request.json(&body)
    } else {
        request
    };
    let Ok(response) = request.send().await else {
        return Ok(failure(0, "internal", "The backend request failed."));
    };
    let status = response.status();
    let content_type = response
        .headers()
        .get(CONTENT_TYPE)
        .and_then(|header| header.to_str().ok())
        .unwrap_or_default()
        .to_owned();
    let Ok(text) = response.text().await else {
        return Ok(failure(
            0,
            "internal",
            "The backend response could not be read.",
        ));
    };

    if status.is_success() && method == Method::POST {
        if route == "/api/providers" {
            if let Some(kind) = kind {
                let _ = tauri::async_runtime::spawn_blocking(move || {
                    if let Some(key) = typed {
                        secrets::save(&app, &kind, &key);
                    }
                    secrets::set_active(&app, &kind);
                })
                .await;
            }
        } else if route == "/api/config/nvd" {
            if let Some(key) = typed {
                let _ =
                    tauri::async_runtime::spawn_blocking(move || secrets::save(&app, "nvd", &key))
                        .await;
            }
        }
    }
    let mut result =
        json!({"status": status.as_u16(), "ok": status.is_success(), "contentType": content_type});
    if let Some(body) = content_type
        .contains("application/json")
        .then(|| serde_json::from_str::<Value>(&text).ok())
        .flatten()
    {
        result["errorCode"] = body["error"]["code"].clone();
        result["errorMessage"] = body["error"]["message"].clone();
        result["body"] = body;
    } else {
        result["text"] = json!(text);
    }
    Ok(result)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn routes_validate_before_url_normalization() {
        assert_eq!(
            allowed_route("/api/audits/1/file?path=one%2Ftwo"),
            Some("/api/audits/1/file")
        );
        for path in [
            "//example.com/api/health",
            "/api/audits-elsewhere",
            "/api/audits/%2e%2e/secret",
            "/api/audits/../secret",
            "/api/audits\\secret",
            "/api/audits\t",
            "/ws",
        ] {
            assert_eq!(allowed_route(path), None, "{path}");
        }
    }

    #[test]
    fn approval_is_session_scoped() {
        let directory = tempfile::tempdir().unwrap();
        let unapproved = tempfile::tempdir().unwrap();
        let approvals = Folders::default();
        let path = directory.path().to_str().unwrap();
        assert!(approvals.approved(path).is_none());
        approvals.approve(directory.path()).unwrap();
        assert!(approvals.approved(path).is_some());
        assert!(approvals
            .approved(unapproved.path().to_str().unwrap())
            .is_none());
    }
}
