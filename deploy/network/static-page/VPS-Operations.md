# Agentum на static-page.ru

Настроено 14 декабря 2026 года. Адрес VPS — 195.208.2.195. Вход по SSH под deploy. Сервер Ubuntu 24.04 x86_64. У Agentum нет веб-интерфейса на корне домена. Ожидается HTTP 404. Статус API доступен на https://static-page.ru/health.

## Как проходит запрос

ПК 2 → https://static-page.ru → Traefik → Caddy → Gateway. Узел Agentum на ПК 1 сам забирает запрос по HTTPS и передаёт его в локальную Strata. Входящие порты домашних ПК открывать не нужно.

Docker Compose запускается из /home/deploy/Agentum-VPS. Файл compose.override.yaml подключает Caddy к существующей сети vinegrape_app-net и отменяет публикацию портов. Traefik из проекта Vinegrape принимает HTTPS на websecure и выпускает сертификаты через letsencrypt. Маршрут Agentum совпадает только с именем static-page.ru. У сайта vinegrape.ru и его API api.vinegrape.ru свои маршруты.

При остановке Traefik прервётся внешний доступ к обоим проектам. При пересоздании сети Vinegrape учитывайте, что к ней подключён Caddy. При обновлении Agentum сохраните .env и compose.override.yaml. Запускайте docker compose из этой папки без флага -f, чтобы загрузились оба файла. Скрипт deploy.sh предназначен для прямой установки на свободные 80 и 443, здесь он не подходит.

## Проверка на VPS

~~~sh
cd "$HOME/Agentum-VPS"
docker compose config -q
docker compose ps
curl -fsS https://static-page.ru/health
curl -sS -o /dev/null -w '%{http_code}\n' https://static-page.ru/v1/models
df -h /
~~~

Ожидается {"ok":true} и 401 без клиентского ключа. В docker compose ps должны отображаться работающие caddy и gateway, у gateway статус healthy. При необходимости остановить только Agentum используйте docker compose stop. Для запуска — docker compose up -d --wait. Том agentum-static-page_gateway_state содержит хеши ключей и статистику. Сохраните его при обновлении. Команда down -v удаляет тома.

## Подключение двух ПК

Ключи группы home сохранены раздельно на первом ПК в папке %LOCALAPPDATA%\Agentum\static-page.ru. Передайте владельцу второго ПК через защищённый канал только pc2-client.txt и архив Agentum-windows-amd64.zip. Не передавайте ключ Strata, папку .agentum, резервные копии или ключ pc1-node.txt. Вставляйте в поля содержимое соответствующего файла. Не публикуйте эти файлы.

1. ПК 1. Запустите Strata с моделью. Проверьте локальный API http://127.0.0.1:47831/v1 в провайдере STRATA. Закройте старую версию Agentum с сохранением работы. Запустите Agentum-Windows\Start-Network.cmd. Откройте «Настройки → Вычислительная сеть», режим «Узел». Укажите https://static-page.ru и ключ из pc1-node.txt. Нажмите «Найти локальные модели». Выберите qwen4-35b-a3b-ud-q4_k_xl, разрешите «Вызовы функций» для Прораба и оставьте один параллельный запрос. Нажмите «Проверить соединение» и «Сохранить». Оставьте оба приложения включёнными.
2. ПК 2. Распакуйте Agentum-windows-amd64.zip, запустите Agentum\Start.cmd. В том же разделе выберите «Клиент», адрес https://static-page.ru и ключ из pc2-client.txt. Включите выбор исполнителей Прорабом, выбор узла и модели. Проверьте соединение и сохраните настройки. Удерживайте карточку роли и выберите провайдер Network и модель pc1/STRATA/qwen4-35b-a3b-ud-q4_k_xl из каталога. Повторите для Кодера, если он тоже должен работать на ПК 1.
3. Для стороннего приложения укажите https://static-page.ru/v1 и отдельный клиентский ключ. Псевдоним orchestrator доступен при регистрации модели из AGENTUM_FOREMAN с поддержкой функций. Если ID в Strata изменился, сверьте ID у узла и AGENTUM_FOREMAN в .env, затем выполните docker compose up -d --wait из каталога Agentum-VPS.
4. Проверка в чате. Попросите Прораба поручить Кодеру на pc1 вычислить 37 + 15 и дождаться ответа. Убедитесь в журнале сети, что работа назначена нужному узлу.

Для отзыва потерянного ключа клиента выполните на VPS из каталога Agentum-VPS команду docker compose exec -T gateway /gateway -state /state -group home -kind client -revoke pc2. Для узла используйте -kind node -revoke pc1. Повторная выдача с -issue вместо -revoke заменит старый ключ. Новый секрет отобразится в терминале только один раз.

## Обслуживание VPS

Контейнер TeamSpeak 3, его образ и пустая Docker-сеть удалены. Резервные копии лежат в /home/deploy/backups/ts3-20261214-1734 и %LOCALAPPDATA%\Agentum\Backups\ts3-20261214-1734. Проверить копию на Ubuntu можно из её папки командой sha256sum -c SHA256SUMS. В архиве data.tar.gz есть база и файлы сервера. Исходная папка /opt/teamspeak оставлена без запущенного сервиса. Не запускайте старый Compose поверх TeamSpeak 6, у него заняты UDP 9987 и TCP 30033.

Журнал Ubuntu ограничен до 256 МиБ в /etc/systemd/journald.conf.d/90-agentum-size.conf. У Agentum ограничена ротация журналов Docker. На момент настройки у сервера 1 vCPU, 960 МиБ RAM, swap 2 ГиБ и диск 9,8 ГиБ. Желательно увеличить диск хотя бы до 20 ГиБ, особенно перед сборкой новых образов сайта. Ubuntu ожидает перезагрузки. Планируйте её на время, когда допустим перерыв в работе сайта и голосового сервера.
