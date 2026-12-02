use std::{collections::HashMap, sync::Mutex};

use tauri::{
    http::{Request, Response},
    webview::{NewWindowResponse, PageLoadEvent},
    AppHandle, Manager, UriSchemeContext, WebviewUrl, WebviewWindowBuilder, WindowEvent, Wry,
};

#[derive(Default)]
pub struct Reports(Mutex<HashMap<String, Vec<u8>>>);

pub fn response(
    context: UriSchemeContext<'_, Wry>,
    request: Request<Vec<u8>>,
) -> Response<Vec<u8>> {
    let report = request
        .uri()
        .path()
        .strip_prefix('/')
        .filter(|id| context.webview_label() == format!("report-{id}"))
        .filter(|_| request.method() == "GET")
        .and_then(|id| {
            context
                .app_handle()
                .state::<Reports>()
                .0
                .lock()
                .unwrap()
                .get(id)
                .cloned()
        });
    match report {
        Some(html) => Response::builder().header("Content-Type", "text/html; charset=utf-8")
            .header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'")
            .header("Cache-Control", "no-store")
            .body(html).unwrap(),
        None => Response::builder().status(404).body(Vec::new()).unwrap(),
    }
}

#[tauri::command]
pub async fn aisai_print_report(app: AppHandle, html: String) -> Result<(), String> {
    if html.len() > 25 * 1024 * 1024 {
        return Err("The report exceeds the 25 MiB limit.".into());
    }
    let id = uuid::Uuid::new_v4().simple().to_string();
    let url: tauri::Url = format!("aisai-report://localhost/{id}")
        .parse()
        .expect("report URL");
    let expected = url.clone();
    let windows_url = format!("http://aisai-report.localhost/{id}");
    let expected_id = id.clone();
    app.state::<Reports>()
        .0
        .lock()
        .unwrap()
        .insert(id.clone(), html.into_bytes());
    let result = WebviewWindowBuilder::new(
        &app,
        format!("report-{id}"),
        WebviewUrl::CustomProtocol(url),
    )
    .title("AISAI Security Report")
    .inner_size(900.0, 750.0)
    .on_new_window(|_, _| NewWindowResponse::Deny)
    .on_navigation(move |url| url == &expected || (cfg!(windows) && url.as_str() == windows_url))
    .on_page_load(move |window, payload| {
        if payload.event() != PageLoadEvent::Finished
            || payload.url().path().trim_start_matches('/') != expected_id
        {
            return;
        }
        #[cfg(target_os = "macos")]
        let _ = window.print();
        #[cfg(not(target_os = "macos"))]
        let _ = window.eval("window.print()");
    })
    .build();
    match result {
        Ok(window) => {
            window.on_window_event(move |event| {
                if matches!(event, WindowEvent::Destroyed) {
                    app.state::<Reports>().0.lock().unwrap().remove(&id);
                }
            });
            Ok(())
        }
        Err(_) => {
            app.state::<Reports>().0.lock().unwrap().remove(&id);
            Err("Could not open the print window.".into())
        }
    }
}
