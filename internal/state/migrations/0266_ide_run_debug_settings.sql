-- Fresh Go IDE project environments and saved Run/Debug configurations.
-- Preserve the schema installed by signed release migrations 0214–0216.
-- The adopted release continues to own its original migration ledger.

CREATE TABLE ide_project_environments (
    project_key        TEXT PRIMARY KEY DEFAULT '',
    target_kind        TEXT NOT NULL DEFAULT 'local',
    connection_id      TEXT,
    root_path          TEXT NOT NULL DEFAULT '',
    workspace_id       TEXT,
    java_home          TEXT,
    go_root            TEXT,
    rust_toolchain     TEXT,
    node_home          TEXT,
    python_interpreter TEXT,
    dotenv_path        TEXT,
    extra_path         TEXT,
    env_vars_json      TEXT NOT NULL DEFAULT '[]',
    created_at         TEXT NOT NULL DEFAULT '',
    updated_at         TEXT NOT NULL DEFAULT '',
    additional_roots_json    TEXT NOT NULL DEFAULT '[]',
    inherit_shell_env        INTEGER NOT NULL DEFAULT 1
);

CREATE INDEX idx_ide_project_environments_root
    ON ide_project_environments(target_kind, root_path);

CREATE TABLE ide_run_configs (
    id                 TEXT PRIMARY KEY DEFAULT '',
    project_key        TEXT NOT NULL DEFAULT '',
    target_kind        TEXT NOT NULL DEFAULT 'local',
    connection_id      TEXT,
    root_path          TEXT NOT NULL DEFAULT '',
    name               TEXT NOT NULL DEFAULT '',
    runner             TEXT NOT NULL DEFAULT 'custom',
    command            TEXT,
    args_json          TEXT NOT NULL DEFAULT '[]',
    cwd                TEXT,
    env_overrides_json TEXT NOT NULL DEFAULT '{}',
    before_launch      TEXT,
    target_path        TEXT,
    test_filter        TEXT,
    created_at         TEXT NOT NULL DEFAULT '',
    updated_at         TEXT NOT NULL DEFAULT '',
    build_flags_json        TEXT NOT NULL DEFAULT '[]',
    env_file                TEXT,
    inherit_shell_env       INTEGER NOT NULL DEFAULT 1,
    sdk_path                TEXT,
    toolchain_id            TEXT,
    compound_ids_json       TEXT NOT NULL DEFAULT '[]',
    maven_profiles_json     TEXT NOT NULL DEFAULT '[]',
    spring_profiles_json    TEXT NOT NULL DEFAULT '[]',
    skip_tests              INTEGER NOT NULL DEFAULT 0,
    offline                 INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX idx_ide_run_configs_project
    ON ide_run_configs(project_key, created_at);
