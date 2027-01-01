"""Build clean portable archives for desktop and network releases.

Never copy a workspace or a live installation into a distributable.
"""
import argparse
import subprocess
import tempfile
import hashlib
import io
import json
import os
import plistlib
import shutil
import struct
import sys
from pathlib import Path
import stat
import tarfile
import zipfile


ROOT = Path(__file__).resolve().parents[1]
DIST = ROOT / "build" / "network-dist" / "static-page"
BIN = DIST / "bin"
RELEASES = ROOT / "build" / "releases"
DEPLOY = ROOT / "deploy" / "network" / "docker"
MODEL = "qwen4-35b-a3b-ud-q4_k_xl"
PROVIDER = "STRATA"
SETTINGS = {
    "model": f"{PROVIDER}/{MODEL}",
    "providers": [{"name": PROVIDER, "endpoint": "http://127.0.0.1:47831/v1", "models": [MODEL]}],
}
ROLES = {
    "version": 1,
    "roles": [
        {"name": "Прораб", "main": True, "system": "Составляй план, поручай исполнителям части работы и проверяй результаты. Дай пользователю итоговый ответ."},
        {"name": "Кодер", "system": "Решай порученные задачи разработки и объясняй решения."},
        {"name": "Проверяющий", "system": "Проверяй решения, указывай ошибки и предлагай тесты."},
    ],
}


def text(path):
    return path.read_text(encoding="utf-8").encode("utf-8")


def json_bytes(data):
    return (json.dumps(data, ensure_ascii=False, indent=2) + "\n").encode("utf-8")


def archive(path, files):
    if path.suffix == ".zip":
        with zipfile.ZipFile(path, "w") as out:
            for name, (payload, mode) in files.items():
                entry = zipfile.ZipInfo(name)
                entry.create_system = 3
                entry.external_attr = (stat.S_IFREG | mode) << 16
                out.writestr(entry, payload, compress_type=zipfile.ZIP_DEFLATED)
        with zipfile.ZipFile(path) as test:
            if test.testzip() is not None or set(test.namelist()) != set(files):
                raise ValueError(f"Invalid archive {path}")
    else:
        with tarfile.open(path, "w:gz") as out:
            for name, (payload, mode) in files.items():
                entry = tarfile.TarInfo(name)
                entry.size, entry.mode = len(payload), mode
                out.addfile(entry, io.BytesIO(payload))
        with tarfile.open(path, "r:gz") as test:
            for name, (payload, mode) in files.items():
                if test.getmember(name).mode != mode or test.extractfile(name).read() != payload:
                    raise ValueError(f"Invalid member {name}")
    print(path.name)
    return hashlib.sha256(path.read_bytes()).hexdigest() + "  " + path.name


def desktop_resources(*, guides=True):
    files = {
        "settings.json": (json_bytes(SETTINGS), 0o600),
        "roles.json": (json_bytes(ROLES), 0o600),
    }
    if guides:
        files["README.md"] = (text(ROOT / "docs" / "network.md"), 0o644)
        files["GitHub.md"] = (text(ROOT / "docs" / "github.md"), 0o644)
        files["Developer.md"] = (text(ROOT / "docs" / "developer.md"), 0o644)
    return files


def mac_bundle(mac):
    if struct.unpack_from("<II", mac) != (0xfeedfacf, 0x0100000c) or struct.unpack_from("<I", mac, 12)[0] != 2:
        raise ValueError("Expected an ARM64 Mach-O executable")
    version = (ROOT / "VERSION").read_text(encoding="utf-8").strip()
    info = plistlib.loads((ROOT / "Agentum.app/Contents/Info.plist").read_bytes())
    info.update(CFBundleVersion=version, CFBundleShortVersionString=version,
                CFBundleExecutable="Agentum", LSMinimumSystemVersion="12.0")
    contents = {
        "Info.plist": (plistlib.dumps(info), 0o644),
        "MacOS/Agentum": (mac, 0o755),
        **{"Resources/" + k: v for k, v in desktop_resources().items()},
    }
    return {"Agentum.app/Contents/" + k: v for k, v in contents.items()}


def build_mac():
    """Build only Apple Silicon. Publish after validating the temporary ZIP."""
    env = dict(os.environ, GOOS="darwin", GOARCH="arm64", GOARM64="v8.0", CGO_ENABLED="0")
    toolchain = ROOT / ".toolchain"
    go = ["go"]
    if os.name == "nt" and (toolchain / "go/bin/go.exe").is_file():
        go = [str(toolchain / "go/bin/go.exe")]
        env.update(GOROOT=str(toolchain / "go"), GOPATH=str(toolchain / "gopath"),
                   GOMODCACHE=str(toolchain / "modules"), GOCACHE=str(toolchain / "cache"))
    elif not shutil.which("go"):
        if sys.platform != "darwin":
            raise SystemExit("Install Go 1.25 or newer.")
        go = ["sh", "scripts/go.sh"]
    version = (ROOT / "VERSION").read_text(encoding="utf-8").strip()
    stamp = "local"
    if shutil.which("git") and (ROOT / ".git").exists():
        stamp = subprocess.run(["git", "rev-parse", "--short", "HEAD"], cwd=ROOT,
                               stdout=subprocess.PIPE, text=True).stdout.strip() or stamp
    flags = (f"-s -w -X main.version={version} -X main.commit={stamp} "
             "-X agentum/internal/network.DefaultGateway=https://static-page.ru")
    RELEASES.mkdir(parents=True, exist_ok=True)
    dest = RELEASES / "Agentum-macos-arm64.zip"
    with tempfile.TemporaryDirectory(dir=RELEASES) as tmp:
        folder = Path(tmp)
        binary = folder / "Agentum"
        print(f"Building Agentum {version} for macOS Apple Silicon...", flush=True)
        subprocess.run([*go, "build", "-mod=readonly", "-trimpath", "-buildvcs=false",
                        "-ldflags", flags, "-o", str(binary), "./cmd/agentum-ui"],
                       env=env, cwd=ROOT, check=True)
        files = mac_bundle(binary.read_bytes())
        if sys.platform == "darwin":
            # Sign the complete app on the Mac, including its resource manifest.
            for name, (data, mode) in files.items():
                path = folder / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_bytes(data)
                path.chmod(mode)
            app = folder / "Agentum.app"
            subprocess.run(["/usr/bin/codesign", "--force", "--sign", "-", str(app)], check=True)
            subprocess.run(["/usr/bin/codesign", "--verify", "--strict", str(app)], check=True)
            files = {p.relative_to(folder).as_posix(): (p.read_bytes(), stat.S_IMODE(p.stat().st_mode))
                     for p in app.rglob("*") if p.is_file()}
        package = folder / dest.name
        archive(package, files)
        package.replace(dest)
    print(f"Built {dest}")


def windows_bundle(win, *, guides=False):
    pe = struct.unpack_from("<I", win, 60)[0]
    if win[:2] != b"MZ" or win[pe:pe+6] != b"PE\0\0\x64\x86":
        raise ValueError("Expected Windows AMD64 executable")
    launcher = (b'@echo off\r\nsetlocal\r\ncd /d "%~dp0" || exit /b 1\r\n'
                b'start "" "%~dp0Agentum.exe" -config settings.json -workspace .\r\n')
    files = desktop_resources(guides=guides)
    files["Agentum.exe"] = (win, 0o755)
    files["Start.cmd"] = (launcher, 0o755)
    return {"Agentum/" + k: v for k, v in files.items()}


def publish_windows():
    """Always package the compiler output, even if the installed EXE is in use."""
    exe = ROOT / "build/windows-amd64/Agentum.exe"
    fresh = exe.with_suffix(".exe.new")
    try:
        win = fresh.read_bytes()
        files = windows_bundle(win, guides=True)
        RELEASES.mkdir(parents=True, exist_ok=True)
        dest = RELEASES / "Agentum-windows-amd64.zip"
        with tempfile.TemporaryDirectory(dir=RELEASES) as tmp:
            package = Path(tmp) / dest.name
            archive(package, files)
            package.replace(dest)
        print(f"Ready to transfer: {dest}", flush=True)
        try:
            fresh.replace(exe)
        except PermissionError:
            if not exe.exists() or exe.read_bytes() != win:
                raise SystemExit("ZIP ready. Local EXE not updated. Close Agentum and rerun Build.cmd.")
        print(f"Built {exe}")
    finally:
        fresh.unlink(missing_ok=True)


def desktop():
    win = (BIN / "Agentum.exe").read_bytes()
    mac = (BIN / "Agentum-macos-arm64").read_bytes()
    RELEASES.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=DIST) as tmp:
        outputs = {
            "Agentum-windows-amd64.zip": windows_bundle(win, guides=True),
            "Agentum-macos-arm64.zip": mac_bundle(mac),
        }
        for name, files in outputs.items():
            print(archive(Path(tmp) / name, files))
        for name in outputs:
            (Path(tmp) / name).replace(RELEASES / name)


def docker(*args):
    subprocess.run(["docker", *args], check=True)


def images():
    # Build with just the static Linux binary. Never send the repository, .env,
    # credentials or local application state to the Docker daemon.
    source = "caddy@sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0"
    proxy = "agentum-static-page-caddy:2.11.9"
    gateway = "agentum-static-page-gateway:1"
    if subprocess.run(["docker", "image", "inspect", source], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode:
        docker("pull", "--platform=linux/amd64", source)
    docker("tag", source, proxy)
    with tempfile.TemporaryDirectory(dir=DIST) as folder:
        ctx = Path(folder)
        (ctx / "Dockerfile").write_bytes(text(DEPLOY / "Dockerfile"))
        (ctx / "agentum-gateway").write_bytes((BIN / "agentum-gateway").read_bytes())
        docker("build", "--platform=linux/amd64", "--network=none", "-t", gateway, str(ctx))
        docker("image", "save", "--platform=linux/amd64", "-o", str(ctx / "images.tar"), gateway, proxy)
        (ctx / "images.tar").replace(DIST / "images.tar")


def server():
    files = {"images.tar": ((DIST / "images.tar").read_bytes(), 0o600)}
    for name in ("deploy.sh", "compose.yaml", "Caddyfile", ".env.example"):
        files[name] = (text(DEPLOY / name), 0o755 if name.endswith(".sh") else 0o644)
    files["README.md"] = (text(ROOT / "docs" / "network.md"), 0o644)
    checksums = [hashlib.sha256(data).hexdigest() + "  " + name for name, (data, _) in files.items()]
    files["SHA256SUMS"] = (("\n".join(checksums) + "\n").encode("ascii"), 0o644)
    return archive(DIST / "Agentum-VPS-ubuntu-amd64.tar.gz", {"Agentum-VPS/" + k: v for k, v in files.items()})


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--publish-windows", action="store_true", help="publish the Windows AMD64 build from Build.cmd")
    mode.add_argument("--build-mac", action="store_true", help="build and package macOS ARM64 only")
    mode.add_argument("--desktop-only", action="store_true", help="package Windows x64 and macOS ARM64 (default)")
    mode.add_argument("--include-gateway", action="store_true", help="also export Linux Docker images and VPS files")
    args = parser.parse_args()
    if args.publish_windows:
        publish_windows()
    elif args.build_mac:
        build_mac()
    else:
        desktop()
    if args.include_gateway:
        images()
        (DIST / "SHA256SUMS").write_bytes((server() + "\n").encode("ascii"))
