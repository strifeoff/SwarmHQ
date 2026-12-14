#!/bin/sh
# Direct HTTPS deployment for static-page.ru. See README.md for existing proxies.
set -eu
cd "$(dirname "$0")"
die() { printf '%s\n' "$*" >&2; exit 1; }
[ "$(uname -m)" = x86_64 ] || die 'Этот комплект рассчитан на Linux x86_64.'
for executable in docker getent curl sha256sum ss; do
    command -v "$executable" >/dev/null || die "Не найдена команда $executable"
done
sha256sum -c SHA256SUMS || die 'Содержимое комплекта изменено. Проверьте архив.'
docker compose version >/dev/null || die 'Нужен плагин Docker Compose.'
[ "$(docker info --format '{{.OSType}}')" = linux ] || die 'Нужен работающий Docker Engine для Linux.'
docker compose config -q
domain=static-page.ru
expected=195.208.2.195
addresses=$(getent ahostsv4 "$domain" | awk '{print $1}' | sort -u)
if [ "$addresses" != "$expected" ]; then
    die "Проверьте DNS. Ожидается $domain → $expected. Сейчас получено ${addresses:-нет адреса}."
fi
if [ -z "$(docker compose ps -q caddy)" ]; then
    listeners=$(ss -H -ltn '( sport = :80 or sport = :443 )')
    if [ -n "$listeners" ]; then
        printf '%s\n' "$listeners" >&2
        die 'Порты 80 или 443 заняты. См. вариант с существующим прокси в README.md.'
    fi
fi
docker image load -i images.tar
docker compose up -d --force-recreate
docker compose ps
echo 'Ожидание HTTPS и проверки Gateway…'
for attempt in $(seq 1 36); do
    if curl --noproxy '*' -fs --max-time 4 --resolve "$domain:443:127.0.0.1" "https://$domain/health" | grep -q '"ok":true'; then
        echo "Готово. Проверьте с обоих ПК https://$domain/health"
        echo 'Выпустите ключи по инструкции в README.md. При обновлении старые ключи остаются в силе.'
        exit 0
    fi
    sleep 3
done
die 'HTTPS пока недоступен. Контейнеры оставлены для диагностики. Проверьте DNS, порты и docker compose logs --tail=60 caddy gateway.'
