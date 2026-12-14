param([switch]$Revoke)
$ErrorActionPreference = 'Stop'
$ssh = "$env:SystemRoot\System32\OpenSSH\ssh.exe"
$userHost = 'deploy@195.208.2.195'
$identity = Join-Path $HOME '.ssh\id_ed25519'
$key = (Get-Content -Raw -LiteralPath "$identity.pub").Trim()
if ($key -cnotmatch '^ssh-ed25519 ([a-zA-Z0-9+/]{68})(?: [^\r\n]*)?$') {
    throw 'Проверьте открытый ключ id_ed25519.pub на этом ПК.'
}
$keyData = $Matches[1]
$options = @('-T','-o','StrictHostKeyChecking=yes','-o','UpdateHostKeys=no',
             '-o','ConnectTimeout=12','-o','ClearAllForwardings=yes','-o','ForwardAgent=no',
             '-o','NumberOfPasswordPrompts=1','-o','IdentitiesOnly=yes','-i',$identity)
$action = 'add'
if ($Revoke) {
    $action = 'revoke'
    Write-Host "Будет удалена только временная запись Agentum для ключа этого ПК на $userHost."
} else {
    Write-Host "SSH  $userHost"
    Write-Host 'Разрешить вход под deploy на 2 часа по существующему открытому ключу этого ПК?'
    Write-Host 'Этот ключ позволит выполнять команды с правами deploy. Переадресация и PTY отключены.'
    Write-Host 'Для досрочного отзыва запустите Revoke-VPS.cmd. Сервисы сервера не меняются.'
}
if ((Read-Host 'Для продолжения введите 1 и нажмите Enter. Любой другой ввод отменит действие') -ne '1') { exit 1 }
Write-Host 'Пароль вводите только в приглашении SSH. При вводе символы не видны.'
$remote = @'
import os, stat, fcntl, base64, datetime, re, pwd
from pathlib import Path
action = "ACTION_HERE"
key = b"KEY_HERE"
marker = b"agentum-temp-195-208-2-195-68e9f4d0"
if pwd.getpwuid(os.getuid()).pw_name != "deploy":
    raise SystemExit("Incorrect user")
raw = base64.b64decode(key, validate=True)
if len(raw) != 51 or not raw.startswith(b"\0\0\0\x0bssh-ed25519\0\0\0 "):
    raise SystemExit("Invalid Ed25519 public key")
os.umask(0o077)
directory = Path.home() / ".ssh"
if directory.is_symlink():
    raise SystemExit("Refusing symlink")
directory.mkdir(mode=0o700, exist_ok=True)
path = directory / "authorized_keys"
flags = os.O_RDWR | os.O_NOFOLLOW
if action == "add":
    flags |= os.O_CREAT
with os.fdopen(os.open(path, flags, 0o600), 'r+b') as f:
    fcntl.flock(f, fcntl.LOCK_EX)
    info = os.fstat(f.fileno())
    if not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid() or info.st_nlink != 1:
        raise SystemExit("Check ownership of authorized_keys")
    data = f.read()
    suffix = b'Z" ssh-ed25519 ' + key + b' ' + marker
    own = re.compile(rb'restrict,expiry-time="[0-9]{14}' + re.escape(suffix))
    lines = data.splitlines(keepends=True)
    kept = [line for line in lines if not own.fullmatch(line.rstrip(b'\r\n'))]
    if action == "revoke":
        if kept != lines:
            f.seek(0)
            f.write(b''.join(kept))
            f.truncate()
        print("Temporary entry removed." if kept != lines else "No temporary entry.")
    elif action == "add":
        if any(key in line.split() for line in kept):
            raise SystemExit("This key is already configured separately. No changes.")
        until = datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(hours=2)
        line = b'restrict,expiry-time="' + until.strftime('%Y%m%d%H%M%S').encode() + suffix + b'\n'
        if data and not data.endswith(b'\n'):
            f.write(b'\n')
        f.write(line)
        print("SSH key valid until " + until.strftime('%Y-%m-%d %H:%M:%S UTC'))
    f.flush()
    os.fsync(f.fileno())
'@
$remote = $remote.Replace('KEY_HERE',$keyData).Replace('ACTION_HERE',$action)
$login = @('-o','PreferredAuthentications=password')
if ($Revoke) { $login = @('-o','PreferredAuthentications=publickey,password') }
$remote | & $ssh @options @login $userHost 'python3 -'
if ($LASTEXITCODE -ne 0) { throw 'Ошибка SSH. Сообщите текст ошибки без паролей и ключей.' }
if ($Revoke) { exit 0 }
& $ssh @options -o BatchMode=yes $userHost 'test "$(id -un)" = deploy'
if ($LASTEXITCODE -ne 0) { throw 'Запись добавлена, но проверка входа по ключу не прошла. Для отзыва запустите Revoke-VPS.cmd.' }
Write-Host 'Готово. Вход по ключу проверен. Напишите в чате «готово».' -ForegroundColor Green
