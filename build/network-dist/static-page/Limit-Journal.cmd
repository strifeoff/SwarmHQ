@echo off
setlocal
title Agentum - Ubuntu journal 256 MiB
echo VPS 195.208.2.195 - Limit the Ubuntu journal to 256 MiB and vacuum old journal archives.
echo Enter your deploy password at the SSH prompt, then at the sudo prompt. Input is hidden.
"%SystemRoot%\System32\OpenSSH\ssh.exe" -tt -o StrictHostKeyChecking=yes -o UpdateHostKeys=no -o ConnectTimeout=15 -o ForwardAgent=no -o ClearAllForwardings=yes -o PreferredAuthentications=password -o NumberOfPasswordPrompts=1 deploy@195.208.2.195 "set -eu; sudo -v; f=/etc/systemd/journald.conf.d/90-agentum-size.conf; sudo -n mkdir -p /etc/systemd/journald.conf.d; test ! -e $f; test ! -L $f; printf '[Journal]\nSystemMaxUse=256M\n' | sudo -n tee $f >/dev/null; sudo -n systemctl restart systemd-journald.service; sudo -n systemctl is-active --quiet systemd-journald.service; sudo -n journalctl --rotate --vacuum-size=256M --quiet; sudo -n journalctl --disk-usage; df -h /; sudo -k; echo DONE"
set "result=%ERRORLEVEL%"
echo Exit status %result%
pause
exit /b %result%
