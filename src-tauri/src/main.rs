#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use std::{
    path::{Path, PathBuf},
    process::Command,
    sync::Mutex,
};
use tauri_plugin_dialog::DialogExt;

#[derive(Default)]
struct Roots(Mutex<Vec<PathBuf>>);

fn run(args: &[&str], paths: &[PathBuf]) -> Result<String, String> {
    let cli = std::env::current_exe()
        .map_err(|err| err.to_string())?
        .with_file_name(format!("logicmap-cli{}", std::env::consts::EXE_SUFFIX));
    let mut cmd = Command::new(cli);
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        cmd.creation_flags(0x08000000);
    }
    let output = cmd
        .args(args)
        .arg("--")
        .args(paths)
        .output()
        .map_err(|err| err.to_string())?;
    if !output.status.success() {
        return Err(String::from_utf8_lossy(&output.stderr).into_owned());
    }
    String::from_utf8(output.stdout).map_err(|err| err.to_string())
}

fn compact(mut paths: Vec<PathBuf>) -> Vec<PathBuf> {
    paths.sort_by_cached_key(|p| p.to_string_lossy().into_owned());
    let mut roots = Vec::new();
    for p in paths {
        if !roots.iter().any(|root: &PathBuf| p.starts_with(root)) {
            roots.push(p)
        }
    }
    roots
}

#[tauri::command]
async fn workspace(
    app: tauri::AppHandle,
    state: tauri::State<'_, Roots>,
    action: String,
    index: usize,
) -> Result<Option<(Vec<PathBuf>, String)>, String> {
    let mut paths = state.0.lock().unwrap().clone();
    match action.as_str() {
        "open" | "add" => {
            let Some(dirs) = app.dialog().file().blocking_pick_folders() else {
                return Ok(None);
            };
            if action == "open" {
                paths.clear()
            }
            for d in dirs {
                paths.push(
                    d.into_path()
                        .map_err(|e| e.to_string())?
                        .canonicalize()
                        .map_err(|e| e.to_string())?,
                )
            }
        }
        "remove" if index < paths.len() => {
            paths.remove(index);
        }
        "refresh" => {}
        _ => return Err("无效的工作区操作".into()),
    }
    let paths = compact(paths);
    let data = if paths.is_empty() {
        String::new()
    } else {
        run(&["workspace", "-json"], &paths)?
    };
    *state.0.lock().unwrap() = paths.clone();
    Ok(Some((paths, data)))
}

fn checked_go_file(root: &Path, relative: &str) -> Result<PathBuf, String> {
    let file = root
        .join(relative)
        .canonicalize()
        .map_err(|e| e.to_string())?;
    if !file.starts_with(root)
        || !file.is_file()
        || file.extension().and_then(|x| x.to_str()) != Some("go")
    {
        return Err("文件不在所选目录内或不是 Go 源文件".into());
    }
    Ok(file)
}

#[tauri::command]
async fn analyze_file(
    state: tauri::State<'_, Roots>,
    index: usize,
    path: String,
    name: String,
) -> Result<String, String> {
    let root = state
        .0
        .lock()
        .unwrap()
        .get(index)
        .cloned()
        .ok_or("请重新打开工作区")?;
    let file = checked_go_file(&root, &path)?;
    run(&["analyze", "-json", "-func", &name], &[file])
}
#[tauri::command]
async fn trace_calls(
    fetch_deps: Option<bool>,
    http_config: Option<String>,
    shard_values: Option<String>,
    shard_profile: Option<String>,
    shard_config: Option<String>,
    state: tauri::State<'_, Roots>,
    index: usize,
    path: String,
    name: String,
    line: usize,
) -> Result<String, String> {
    let roots = state.0.lock().unwrap().clone();
    let root = roots.get(index).ok_or("请重新打开工作区")?;
    checked_go_file(root, &path)?;
    run(
        &[
            "trace",
            "-json",
            "-cache-source",
            "-depth",
            "32",
            "-shard-values",
            shard_values.as_deref().unwrap_or(""),
            "-shard-profile",
            shard_profile.as_deref().unwrap_or(""),
            "-shard-config",
            shard_config.as_deref().unwrap_or(""),
            "-http-config",
            http_config.as_deref().unwrap_or(""),
            if fetch_deps.unwrap_or(false) {
                "-fetch-deps"
            } else {
                "-fetch-deps=false"
            },
            "-logic",
            "-root",
            &index.to_string(),
            "-file",
            &path,
            "-line",
            &line.to_string(),
            "-func",
            &name,
        ],
        &roots,
    )
}
#[tauri::command]
async fn trace_api(
    fetch_deps: Option<bool>,
    http_config: Option<String>,
    shard_values: Option<String>,
    shard_profile: Option<String>,
    shard_config: Option<String>,
    state: tauri::State<'_, Roots>,
    method: String,
    url: String,
    repo: usize,
) -> Result<String, String> {
    let roots = state.0.lock().unwrap().clone();
    if roots.is_empty() || !url.starts_with('/') || !method.chars().all(|x| x.is_ascii_uppercase())
    {
        return Err("请刷新工作区后重新选择接口".into());
    }
    run(
        &[
            "api",
            "trace",
            "-json",
            "-cache-source",
            "-depth",
            "32",
            "-shard-values",
            shard_values.as_deref().unwrap_or(""),
            "-shard-profile",
            shard_profile.as_deref().unwrap_or(""),
            "-shard-config",
            shard_config.as_deref().unwrap_or(""),
            "-http-config",
            http_config.as_deref().unwrap_or(""),
            if fetch_deps.unwrap_or(false) {
                "-fetch-deps"
            } else {
                "-fetch-deps=false"
            },
            "-logic",
            "-repo",
            &repo.to_string(),
            &method,
            &url,
        ],
        &roots,
    )
}
#[tauri::command]
async fn pick_config(app: tauri::AppHandle) -> Result<Option<String>, String> {
    let Some(file) = app.dialog().file().blocking_pick_file() else {
        return Ok(None);
    };
    Ok(Some(
        file.into_path()
            .map_err(|e| e.to_string())?
            .to_string_lossy()
            .into_owned(),
    ))
}
#[tauri::command]
async fn redis_callers(
    state: tauri::State<'_, Roots>,
    key: String,
    mode: String,
    source: String,
    env: String,
    access: String,
) -> Result<String, String> {
    let roots = state.0.lock().unwrap().clone();
    if roots.is_empty() {
        return Err("请重新打开工作区".into());
    }
    run(
        &[
            "api",
            "callers",
            "-json",
            "-config",
            &source,
            "-config-env",
            &env,
            match mode.as_str() {
                "redisPrefix" => "-redis-prefix",
                "redisConfig" => "-redis-config",
                "redisKey" => "-redis-key",
                _ => return Err("Redis 查询类型无效".into()),
            },
            &key,
            "-access",
            &access,
        ],
        &roots,
    )
}
#[tauri::command]
async fn apollo_callers(
    state: tauri::State<'_, Roots>,
    key: String,
    namespace: String,
    env: String,
) -> Result<String, String> {
    let roots = state.0.lock().unwrap().clone();
    if roots.is_empty() {
        return Err("请重新打开工作区".into());
    }
    run(
        &[
            "api",
            "callers",
            "-json",
            "-apollo",
            &key,
            "-namespace",
            &namespace,
            "-config-env",
            &env,
        ],
        &roots,
    )
}
#[tauri::command]
async fn database_callers(
    state: tauri::State<'_, Roots>,
    table: String,
    column: String,
    access: String,
) -> Result<String, String> {
    let roots = state.0.lock().unwrap().clone();
    if roots.is_empty() {
        return Err("请重新打开工作区".into());
    }
    run(
        &[
            "api", "callers", "-json", "-table", &table, "-column", &column, "-access", &access,
        ],
        &roots,
    )
}
#[tauri::command]
async fn api_callers(
    state: tauri::State<'_, Roots>,
    rpc: Option<String>,
    name: Option<String>,
    index: Option<usize>,
    path: Option<String>,
    line: Option<usize>,
) -> Result<String, String> {
    let roots = state.0.lock().unwrap().clone();
    if roots.is_empty() {
        return Err("请重新打开工作区".into());
    }
    match (rpc, name, index, path, line) {
        (Some(method), None, None, None, None) => {
            run(&["api", "callers", "-json", "-rpc", &method], &roots)
        }
        (None, Some(func), None, None, None) => {
            run(&["api", "callers", "-json", "-func", &func], &roots)
        }
        (None, Some(func), Some(i), Some(file), Some(n)) => {
            // Cache indices are virtual. The CLI matches file names only against
            // its index, never opens a caller-supplied path for this query.
            if let Some(root) = roots.get(i) {
                checked_go_file(root, &file)?;
            }
            run(
                &[
                    "api",
                    "callers",
                    "-json",
                    "-func",
                    &func,
                    "-root",
                    &i.to_string(),
                    "-file",
                    &file,
                    "-line",
                    &n.to_string(),
                ],
                &roots,
            )
        }
        _ => Err("请选择 gRPC 方法或函数".into()),
    }
}
#[tauri::command]
async fn ai_analysis(
    state: tauri::State<'_, Roots>,
    mode: String,
    provider: String,
    model: String,
    question: String,
    preview: bool,
    check: String,
    refresh: bool,
    method: String,
    url: String,
    repo: usize,
    name: Option<String>,
    index: Option<usize>,
    path: Option<String>,
    line: Option<usize>,
    number: Option<usize>,
) -> Result<String, String> {
    let roots = state.0.lock().unwrap().clone();
    if roots.is_empty()
        || (!preview && check.len() != 64)
        || !matches!(provider.as_str(), "codex" | "openai")
    {
        return Err("请重新预览当前工作区".into());
    }
    tauri::async_runtime::spawn_blocking(move || {
        let mut args = vec![
            "api",
            if mode == "sql" { "callers" } else { "trace" },
            "-json",
            "-ai",
            &mode,
            "-ai-provider",
            &provider,
            "-ai-model",
            &model,
            "-question",
            &question,
        ];
        if preview {
            args.push("-ai-preview")
        } else {
            args.extend(["-ai-check", &check])
        }
        if refresh {
            args.push("-ai-refresh")
        }
        if mode == "sql" {
            if let (Some(func), Some(root), Some(file), Some(decl), Some(id)) =
                (name, index, path, line, number)
            {
                let (r, l, n) = (root.to_string(), decl.to_string(), id.to_string());
                args.extend([
                    "-func", &func, "-file", &file, "-root", &r, "-line", &l, "-ai-path", &n,
                ]);
                return run(&args, &roots);
            }
        } else if matches!(mode.as_str(), "flow" | "gaps" | "ask" | "impact")
            && url.starts_with('/')
            && !method.is_empty()
            && method.chars().all(|x| x.is_ascii_uppercase())
        {
            let repo = repo.to_string();
            args.extend(["-repo", &repo, &method, &url]);
            return run(&args, &roots);
        }
        Err("请重新选择分析目标".into())
    })
    .await
    .map_err(|e| e.to_string())?
}

fn main() {
    tauri::Builder::default()
        .manage(Roots::default())
        .plugin(tauri_plugin_dialog::init())
        .invoke_handler(tauri::generate_handler![
            workspace,
            analyze_file,
            trace_calls,
            trace_api,
            ai_analysis,
            pick_config,
            redis_callers,
            apollo_callers,
            database_callers,
            api_callers
        ])
        .run(tauri::generate_context!())
        .expect("failed to start LogicMap");
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn compact_overlap() {
        let root = PathBuf::from("root");
        assert_eq!(
            compact(vec![
                root.join("child"),
                root.clone(),
                root.clone(),
                PathBuf::from("root2")
            ]),
            vec![root, PathBuf::from("root2")]
        );
    }
    #[test]
    fn deny_outside() {
        let dir = Path::new(env!("CARGO_MANIFEST_DIR"))
            .canonicalize()
            .unwrap();
        assert!(checked_go_file(&dir, "../main.go").is_err());
        assert!(checked_go_file(&dir, "Cargo.toml").is_err());
    }
}
