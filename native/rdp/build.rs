use std::{env, path::PathBuf, process::Command};

fn main() {
    println!("cargo:rerun-if-changed=openssl.py");
    println!("cargo:rerun-if-changed=src/transport.c");
    if env::var_os("CARGO_FEATURE_DESKTOP").is_none() {
        return;
    }
    let target = env::var("TARGET").unwrap();
    if target.ends_with("apple-darwin") {
        println!("cargo:rerun-if-changed=src/video.c");
        cc::Build::new().file("src/video.c").compile("rdp_video");
        for framework in ["VideoToolbox", "CoreMedia", "CoreVideo", "CoreFoundation"] {
            println!("cargo:rustc-link-lib=framework={framework}");
        }
    }
    let windows = target.ends_with("windows-msvc");
    let mut build = Command::new(if cfg!(windows) { "python" } else { "python3" });
    if windows {
        let tool = cc::windows_registry::find_tool(&target, "nmake.exe").expect("MSVC nmake");
        build.envs(tool.get_envs()).env("NMAKE", tool.path());
    }
    let output = build
        .args(["-B", "openssl.py", &target])
        .output()
        .expect("Python 3");
    assert!(
        output.status.success(),
        "{}",
        String::from_utf8_lossy(&output.stderr)
    );
    let root = PathBuf::from(String::from_utf8(output.stdout).unwrap().trim());
    cc::Build::new()
        .include(root.join("include"))
        .file("src/transport.c")
        .compile("rdp_transport");
    println!("cargo:rustc-link-search=native={}", root.display());
    if windows {
        for name in ["libssl", "libcrypto"] {
            println!("cargo:rustc-link-lib=static={name}");
        }
        for name in ["user32", "crypt32", "advapi32", "bcrypt", "ws2_32"] {
            println!("cargo:rustc-link-lib={name}");
        }
    } else {
        println!("cargo:rustc-link-lib=static=ssl");
        println!("cargo:rustc-link-lib=static=crypto");
    }
}
