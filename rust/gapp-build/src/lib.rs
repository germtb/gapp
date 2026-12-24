use std::collections::BTreeMap;
use std::error::Error;
use std::fs;
use std::path::{Path, PathBuf};

use serde::Deserialize;

#[derive(Debug, Default, Deserialize)]
#[serde(rename_all = "camelCase")]
struct GappConfig {
    #[serde(default)]
    proto: Option<String>,
    #[serde(default)]
    codegen: CodegenSection,
}

#[derive(Debug, Default, Deserialize)]
#[serde(rename_all = "camelCase")]
struct CodegenSection {
    #[serde(default)]
    rust: RustCodegenConfig,
}

#[derive(Debug, Default, Deserialize)]
#[serde(rename_all = "camelCase")]
struct RustCodegenConfig {
    #[serde(default)]
    extern_paths: BTreeMap<String, String>,
    #[serde(default)]
    type_attributes: BTreeMap<String, String>,
    #[serde(default)]
    field_attributes: BTreeMap<String, String>,
    #[serde(default)]
    btree_map: Vec<String>,
    #[serde(default)]
    shared_models: Vec<String>,
}

/// Compiles all `.proto` files configured in the nearest ancestor `gapp.json` using Prost + Protox.
pub fn compile() -> Result<(), Box<dyn Error>> {
    Builder::from_gapp_json()?.compile()
}

/// Compiles only `codegen.rust.sharedModels` from `gapp.json` without `externPaths`,
/// suitable for a shared domain crate (`protocol`) that does not depend on the `gapp` server runtime.
pub fn compile_shared_models() -> Result<(), Box<dyn Error>> {
    let mut b = Builder::from_gapp_json()?;
    if b.shared_models.is_empty() {
        return Err("gapp.json has no codegen.rust.sharedModels configured".into());
    }
    let files = b.shared_models.clone();
    b.proto_files = Some(files);
    b.apply_extern_paths = false;
    b.compile()
}

/// Configurable Prost build builder seeded from `gapp.json`.
pub struct Builder {
    project_root: PathBuf,
    proto_dir: PathBuf,
    proto_files: Option<Vec<String>>,
    shared_models: Vec<String>,
    extern_paths: BTreeMap<String, String>,
    type_attributes: BTreeMap<String, String>,
    field_attributes: BTreeMap<String, String>,
    btree_map: Vec<String>,
    include_file: Option<PathBuf>,
    apply_extern_paths: bool,
}

impl Builder {
    /// Discovers `gapp.json` by walking upward from `CARGO_MANIFEST_DIR`.
    pub fn from_gapp_json() -> Result<Self, Box<dyn Error>> {
        let manifest_dir = PathBuf::from(std::env::var("CARGO_MANIFEST_DIR")?);
        let config_path = find_gapp_json(&manifest_dir)
            .ok_or_else(|| format!("gapp.json not found in {} or any parent", manifest_dir.display()))?;
        Self::from_config_file(&config_path)
    }

    /// Loads build configuration from an explicit `gapp.json` path.
    pub fn from_config_file(config_path: impl AsRef<Path>) -> Result<Self, Box<dyn Error>> {
        let config_path = config_path.as_ref();
        println!("cargo:rerun-if-changed={}", config_path.display());
        let project_root = config_path
            .parent()
            .unwrap_or_else(|| Path::new("."))
            .to_path_buf();
        let raw = fs::read_to_string(config_path)?;
        let cfg: GappConfig = serde_json::from_str(&raw)?;
        let proto_rel = cfg.proto.unwrap_or_else(|| "proto".to_string());
        let proto_dir = if Path::new(&proto_rel).is_absolute() {
            PathBuf::from(proto_rel)
        } else {
            project_root.join(proto_rel)
        };
        Ok(Self {
            project_root,
            proto_dir,
            proto_files: None,
            shared_models: cfg.codegen.rust.shared_models,
            extern_paths: cfg.codegen.rust.extern_paths,
            type_attributes: cfg.codegen.rust.type_attributes,
            field_attributes: cfg.codegen.rust.field_attributes,
            btree_map: cfg.codegen.rust.btree_map,
            include_file: None,
            apply_extern_paths: true,
        })
    }

    pub fn proto_files<I, S>(mut self, files: I) -> Self
    where
        I: IntoIterator<Item = S>,
        S: Into<String>,
    {
        self.proto_files = Some(files.into_iter().map(Into::into).collect());
        self
    }

    pub fn extern_path(mut self, proto_path: impl Into<String>, rust_path: impl Into<String>) -> Self {
        self.extern_paths.insert(proto_path.into(), rust_path.into());
        self
    }

    pub fn without_extern_paths(mut self) -> Self {
        self.apply_extern_paths = false;
        self
    }

    pub fn type_attribute(mut self, path: impl Into<String>, attr: impl Into<String>) -> Self {
        self.type_attributes.insert(path.into(), attr.into());
        self
    }

    pub fn field_attribute(mut self, path: impl Into<String>, attr: impl Into<String>) -> Self {
        self.field_attributes.insert(path.into(), attr.into());
        self
    }

    pub fn btree_map<I, S>(mut self, paths: I) -> Self
    where
        I: IntoIterator<Item = S>,
        S: Into<String>,
    {
        self.btree_map.extend(paths.into_iter().map(Into::into));
        self
    }

    pub fn include_file(mut self, path: impl Into<PathBuf>) -> Self {
        self.include_file = Some(path.into());
        self
    }

    pub fn compile(self) -> Result<(), Box<dyn Error>> {
        let _ = &self.project_root;
        println!("cargo:rerun-if-changed={}", self.proto_dir.display());

        let protos: Vec<PathBuf> = match self.proto_files {
            Some(list) => list
                .into_iter()
                .map(|rel| {
                    let p = Path::new(&rel);
                    if p.is_absolute() {
                        p.to_path_buf()
                    } else {
                        self.proto_dir.join(p)
                    }
                })
                .collect(),
            None => collect_protos(&self.proto_dir)?,
        };
        if protos.is_empty() {
            return Err(format!("no .proto files found in {}", self.proto_dir.display()).into());
        }
        for p in &protos {
            println!("cargo:rerun-if-changed={}", p.display());
        }

        let fds = protox::compile(&protos, [&self.proto_dir])?;
        let mut config = prost_build::Config::new();
        if self.apply_extern_paths {
            for (proto_path, rust_path) in &self.extern_paths {
                config.extern_path(proto_path, rust_path);
            }
        }
        for (path, attr) in &self.type_attributes {
            config.type_attribute(path, attr);
        }
        for (path, attr) in &self.field_attributes {
            config.field_attribute(path, attr);
        }
        if !self.btree_map.is_empty() {
            config.btree_map(&self.btree_map);
        }
        if let Some(inc) = &self.include_file {
            config.include_file(inc);
        }
        config.compile_fds(fds)?;
        Ok(())
    }
}

fn find_gapp_json(start: &Path) -> Option<PathBuf> {
    let mut dir = Some(start);
    while let Some(cur) = dir {
        let candidate = cur.join("gapp.json");
        if candidate.is_file() {
            return Some(candidate);
        }
        dir = cur.parent();
    }
    None
}

fn collect_protos(dir: &Path) -> Result<Vec<PathBuf>, Box<dyn Error>> {
    let mut out = Vec::new();
    walk_protos(dir, &mut out)?;
    out.sort();
    Ok(out)
}

fn walk_protos(dir: &Path, out: &mut Vec<PathBuf>) -> Result<(), Box<dyn Error>> {
    for entry in fs::read_dir(dir)? {
        let path = entry?.path();
        if path.is_dir() {
            walk_protos(&path, out)?;
        } else if path.extension().and_then(|s| s.to_str()) == Some("proto") {
            out.push(path);
        }
    }
    Ok(())
}
