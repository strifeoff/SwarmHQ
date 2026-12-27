"""Build the Docker update for an existing Ubuntu AMD64 Agentum installation."""
import hashlib
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile

root = Path(__file__).resolve().parents[1]
docker = root / "deploy/network/docker"
release = root / "build/releases"
release.mkdir(parents=True, exist_ok=True)
env = dict(os.environ, GOOS="linux", GOARCH="amd64", GOAMD64="v1", CGO_ENABLED="0")
with tempfile.TemporaryDirectory(dir=release) as folder:
    tmp = Path(folder)
    binary = tmp / "agentum-gateway"
    subprocess.run(["go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false",
                    "-ldflags", "-s -w", "-o", str(binary), "./cmd/agentum-gateway"],
                   cwd=root, env=env, check=True)
    for name in ("Dockerfile", "update-gateway.sh"):
        (tmp / name).write_bytes((docker / name).read_bytes().replace(b"\r\n", b"\n"))
    files = [binary, tmp / "Dockerfile", tmp / "update-gateway.sh"]
    checks = "".join(hashlib.sha256(f.read_bytes()).hexdigest() + "  " + f.name + "\n" for f in files)
    (tmp / "SHA256SUMS").write_bytes(checks.encode("ascii"))
    files.append(tmp / "SHA256SUMS")
    package = tmp / "Agentum-gateway-update-linux-amd64.tar.gz"
    with tarfile.open(package, "w:gz") as out:
        for f in files:
            out.add(f, arcname="Agentum-Gateway/" + f.name)
    with tarfile.open(package) as check:
        for f in files:
            if check.extractfile("Agentum-Gateway/" + f.name).read() != f.read_bytes():
                raise ValueError(f.name)
    package.replace(release / package.name)
    print(release / package.name)
