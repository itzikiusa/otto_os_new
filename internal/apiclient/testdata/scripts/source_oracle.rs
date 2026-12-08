//! CODE ONLY: coordinator-built source-exact script oracle, never a daemon.
//! The original module is included byte-for-byte rather than a reimplementation.
//! Build provenance must verify source/lock/features against source-oracle-plan.json.
//! This development-only absolute source path is intentionally not distributable.

#[path = "/Users/otto-dev/claude_ade/crates/otto-apiclient/src/scripts.rs"]
mod source_scripts;

fn main() -> std::process::ExitCode {
    let mut args = std::env::args_os().skip(1);
    if args.next().as_deref() != Some(std::ffi::OsStr::new("apiclient-script"))
        || args.next().is_some()
    {
        return std::process::ExitCode::from(2);
    }
    if source_scripts::child_main() {
        std::process::ExitCode::SUCCESS
    } else {
        std::process::ExitCode::FAILURE
    }
}
