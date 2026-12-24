# Telegram-бот для Kindle

Бот отправляет EPUB на сохранённый адрес пользователя в домене `@kindle.com`. Книги FB2 он преобразует в EPUB 3. Один Docker-образ содержит бот, `fbc 2.2.1` и официальный Calibre 9.21.0.

## Сборка и запуск

```sh
make docker
cp config.example.yaml config.yaml
```

В `config.yaml` задайте SMTP-сервер, порт, режим TLS и адрес отправителя. Укажите секреты в YAML или экспортируйте `TELEGRAM_BOT_TOKEN`, `AUTH_SIGNING_KEY` и, при SMTP-аутентификации, `SMTP_PASSWORD`. Для ключа подписи требуется минимум 32 байта. Сохраните один ключ для бота и административных команд.

```sh
docker volume create kindle-data
docker run -d --name kindle-bot \
  --mount "type=bind,src=$PWD/config.yaml,dst=/app/config.yaml,readonly" \
  --mount type=volume,src=kindle-data,dst=/app/data \
  -e TELEGRAM_BOT_TOKEN -e AUTH_SIGNING_KEY -e SMTP_PASSWORD -e TELEGRAM_PROXY_PASSWORD \
  kindle-telegram-bot run
```

При замене контейнера подключите тот же том `kindle-data`: в нём находятся SQLite-база с Telegram ID и Kindle-адресами. Процесс работает от `65532:65532`. При использовании каталогов хоста дайте этому UID доступ на чтение к конфигурации и на запись к каталогу базы.

Для первичной регистрации администратор выдаёт токен на конкретный Telegram ID. В примере токен действует один час.

```sh
docker run --rm \
  --mount "type=bind,src=$PWD/config.yaml,dst=/app/config.yaml,readonly" \
  -e AUTH_SIGNING_KEY \
  kindle-telegram-bot admin issue-token --telegram-id 123456789 --ttl 1h
```

Пользователь отправляет боту в личном чате `/auth <токен>`, задаёт адрес командой `/email reader@kindle.com` и добавляет SMTP-адрес отправителя в список разрешённых отправителей Kindle. После этого можно присылать FB2 и EPUB размером до 20 000 000 байт включительно.

### Логи

Команда `run` пишет в stdout по одному JSON-объекту на строку. У каждой записи есть поля `time`, `level` и `msg`. Для просмотра логов контейнера используйте `docker logs -f kindle-bot`.

Минимальный уровень задаёт `log.level` в YAML, по умолчанию `info`. При `debug` видны также создание компонентов и выполнение хуков Fx. События Fx помечены полем `"component":"fx"`, ошибки запуска имеют уровень `ERROR`.

При ошибке отправки письма ищите запись уровня `ERROR` с полем `"component":"smtp"`. Поле `stage` показывает этап сбоя, например `auth` или `rcpt_to`. При отказе сервера в записи есть числовой `smtp_code` и, если сервер его прислал, расширенный код `enhanced_status`. При сетевом сбое смотрите поле `reason`.

Для ошибок Telegram поле `error` содержит операцию (например, `getFile`), а при наличии — HTTP-код, время ожидания перед повтором или причину сетевого сбоя. Ошибки обработки обновления можно найти по `update_id`. Отказы проверки файлов и токенов, а также переход к резервному конвертеру пишутся на уровне `WARN`.

### Прокси для Telegram

Чтобы направить запросы Bot API и скачивание книг из Telegram через прокси, добавьте его в существующий раздел `telegram` файла `config.yaml`:

```yaml
telegram:
  proxy:
    url: "socks5://proxy.example.org:1080"
    username: "reader"
```

Поддерживаются схемы `http`, `https`, `socks5` и `socks5h`. Для прокси с авторизацией задайте пароль в `telegram.proxy.password` или передайте секрет `TELEGRAM_PROXY_PASSWORD`. Для прокси без авторизации достаточно URL. Если раздел `proxy` отсутствует или URL пуст и учётные данные не заданы, бот подключается к Telegram напрямую. SMTP всегда использует отдельное соединение с почтовым сервером.

## Проверка поставки

Для локальной сборки и проверки обеих архитектур используйте Docker с поддержкой запуска Linux/arm64 и Linux/amd64 и загрузки многоплатформенного образа в локальное хранилище.

```sh
make docker PLATFORMS=linux/arm64,linux/amd64
make docker-test PLATFORMS=linux/arm64,linux/amd64
```

`docker-test` компилирует сквозной Go-тест для каждой платформы, запускает его с конвертерами из собранного образа и проверяет вложения из двух тестовых писем через EPUBCheck 5.4.0. Для проверки используются локальные имитаторы Telegram и SMTP. Нужны Go, Docker, curl, unzip и shasum. Чтобы использовать уже загруженный официальный архив EPUBCheck, задайте `EPUBCHECK_ZIP` при запуске теста. Проверка SHA-256 выполняется в обоих случаях.
