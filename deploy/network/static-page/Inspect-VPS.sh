set -u
echo '=== VPS ==='
id -un
id -nG
. /etc/os-release
echo "$PRETTY_NAME $(uname -m) $(uname -r)"
echo "$HOME"
printf 'vCPU '; nproc
uptime
free -h
df -h / "$HOME" /var/lib/docker 2>/dev/null | sort -u
df -ih /
command -v swapon >/dev/null && swapon --noheadings --show=SIZE,USED
if sudo -n true 2>/dev/null; then echo 'sudo non-interactive available'; else echo 'no noninteractive sudo'; fi
if [ -e /var/run/reboot-required ]; then echo 'reboot flag present'; fi
ps -eo comm,%cpu,%mem,rss --sort=-rss | head -n 12
echo '=== Services ==='
systemctl list-units --type=service --state=failed --no-pager --no-legend | awk '{print $1}'
systemctl list-unit-files --type=service --no-pager --no-legend | grep -Ei 'teamspeak|ts[36]|nginx|apache|traefik|caddy|haproxy|agentum' || true
ss -H -ltn '( sport = :80 or sport = :443 or sport = :8787 or sport = :8743 or sport = :30033 or sport = :10011 )' | head -20
ss -H -lun '( sport = :9987 or sport = :9988 or sport = :9989 )' | head -10
echo '=== Docker ==='
if docker info --format 'Docker {{.ServerVersion}} {{.LoggingDriver}} {{.DockerRootDir}}' 2>/dev/null; then d=(docker)
elif sudo -n docker info --format 'Docker {{.ServerVersion}} {{.LoggingDriver}} {{.DockerRootDir}}' 2>/dev/null; then d=(sudo -n docker)
else echo 'No access to Docker under deploy'; exit 0; fi
"${d[@]}" compose version
"${d[@]}" compose ls -a
"${d[@]}" ps -a --format '{{.Names}} {{.Image}} {{.Status}} {{.Ports}}' | head -40
"${d[@]}" stats --no-stream --format '{{.Name}} {{.CPUPerc}} {{.MemUsage}} {{.PIDs}}' | head -40
"${d[@]}" system df
for name in Agentum-VPS Agentum-VPS-ubuntu-amd64.tar.gz; do
  if [ -e "$HOME/$name" ]; then echo "Already exists $name"; fi
done
# end
