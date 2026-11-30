fn main() {
    let commands = &[
        "aisai_status_get",
        "aisai_update_check",
        "aisai_update_install",
        "aisai_http",
        "aisai_folder_choose",
        "aisai_secret_has",
        "aisai_secret_forget",
        "aisai_open_external",
        "aisai_set_menu",
        "aisai_print_report",
    ];
    let manifest = tauri_build::AppManifest::new().commands(commands);
    tauri_build::try_build(tauri_build::Attributes::new().app_manifest(manifest))
        .expect("could not generate desktop capabilities");
}
