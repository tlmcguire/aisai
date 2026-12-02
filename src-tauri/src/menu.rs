use std::collections::HashMap;

use tauri::{
    menu::{MenuBuilder, MenuItem, SubmenuBuilder},
    AppHandle,
};

pub const COMMANDS: &[&str] = &[
    "open-folder",
    "settings",
    "about",
    "save",
    "undo",
    "redo",
    "export-pdf",
    "export-html",
    "shortcuts",
    "tutorials",
];

pub fn build(
    app: &AppHandle,
    labels: &HashMap<String, String>,
    shortcuts: &HashMap<String, String>,
) -> tauri::Result<()> {
    let label = |id: &str, fallback: &'static str| {
        labels
            .get(id)
            .map(String::as_str)
            .filter(|label| label.chars().count() <= 80 && !label.chars().any(char::is_control))
            .unwrap_or(fallback)
    };
    let item = |id: &str, fallback, shortcut: &str| {
        let key = shortcuts
            .get(shortcut)
            .filter(|key| key.len() <= 40 && key.bytes().all(|b| b.is_ascii_graphic()))
            .map(String::as_str);
        MenuItem::with_id(app, id, label(id, fallback), true, key)
            .or_else(|_| MenuItem::with_id(app, id, label(id, fallback), true, None::<&str>))
    };
    let preferences = item("settings", "Settings…", "app.settings")?;
    let about = item("about", "About AISAI", "")?;
    let mut file = SubmenuBuilder::new(app, label("file", "File"))
        .item(&item("open-folder", "Open Folder…", "file.open-folder")?)
        .item(&item("save", "Save", "file.save")?)
        .separator()
        .item(&item(
            "export-pdf",
            "Export Report as PDF…",
            "file.export-pdf",
        )?)
        .item(&item("export-html", "Export Report as HTML", "")?);
    if !cfg!(target_os = "macos") {
        file = file.separator().item(&preferences).quit();
    }
    let edit = SubmenuBuilder::new(app, label("edit", "Edit"))
        .item(&item("undo", "Undo", "edit.undo")?)
        .item(&item("redo", "Redo", "edit.redo")?)
        .separator()
        .cut()
        .copy()
        .paste()
        .select_all()
        .build()?;
    let window = SubmenuBuilder::new(app, "Window")
        .minimize()
        .maximize()
        .close_window()
        .build()?;
    let mut help = SubmenuBuilder::new(app, "Help")
        .item(&item("tutorials", "Tutorials", "")?)
        .item(&item("shortcuts", "Keyboard Shortcuts", "app.shortcuts")?);
    if !cfg!(target_os = "macos") {
        help = help.item(&about);
    }
    let mut menu = MenuBuilder::new(app);
    if cfg!(target_os = "macos") {
        let aisai = SubmenuBuilder::new(app, "AISAI")
            .item(&about)
            .separator()
            .item(&preferences)
            .separator()
            .hide()
            .hide_others()
            .show_all()
            .separator()
            .quit()
            .build()?;
        menu = menu.item(&aisai);
    }
    app.set_menu(
        menu.items(&[&file.build()?, &edit, &window, &help.build()?])
            .build()?,
    )?;
    Ok(())
}

#[tauri::command]
pub async fn aisai_set_menu(
    app: AppHandle,
    labels: HashMap<String, String>,
    shortcuts: HashMap<String, String>,
) -> Result<(), String> {
    let menu_app = app.clone();
    app.run_on_main_thread(move || {
        if let Err(error) = build(&menu_app, &labels, &shortcuts) {
            eprintln!("AISAI could not update the native menu: {error}");
        }
    })
    .map_err(|_| "Could not update the native menu.".into())
}
