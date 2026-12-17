# Проверка gRPC — iter28

Все команды выполняются из корня репозитория. Нужен Go 1.26 или новее.
Кейсы 1–4 выполняются последовательно на одном сервере до запуска агента.
В остальных кейсах перезапускайте сервер, когда это указано. `-r=false` запускает
пустое хранилище в памяти, `-r=true` восстанавливает метрики из файла.
Агент и сервер запускаются в отдельных терминалах; штатно останавливайте агент
раньше сервера. `Ctrl+C` отправляет обрабатываемый приложениями `SIGINT`.

gRPC использует protobuf без TLS. `KEY` и `CRYPTO_KEY` относятся к HTTP-транспорту.
Схема для команд ниже находится в `internal/proto/metrics.proto`.

## Подготовка

Соберите приложения и установите инструмент проверки в отдельный каталог:

```sh
go build -o /tmp/metrics-iter28-server ./cmd/server
go build -o /tmp/metrics-iter28-agent ./cmd/agent
mkdir -p /tmp/metrics-iter28-tools/bin /tmp/metrics-iter28-manual
GOPROXY=https://proxy.golang.org GOBIN=/tmp/metrics-iter28-tools/bin \
  go install github.com/fullstorydev/grpcurl/cmd/grpcurl@v1.9.3
```

`grpcurl` читает `.proto` и передаёт JSON из `-d` как protobuf-запрос;
`-H` добавляет metadata. См. [инструкцию grpcurl](https://github.com/fullstorydev/grpcurl/tree/v1.9.3#usage).
Отдельная установка `protoc` для этих проверок не нужна.

В каждом тестовом терминале очистите настройки, которые могут переопределять флаги:

```sh
unset CONFIG ADDRESS GRPC_ADDRESS TRUSTED_SUBNET KEY CRYPTO_KEY DATABASE_DSN
unset STORE_INTERVAL STORE_FILE FILE_STORAGE_PATH RESTORE AUDIT_FILE AUDIT_URL
unset REPORT_INTERVAL POLL_INTERVAL RATE_LIMIT
```

В терминале для запросов определите сокращение:

```sh
grpc_metrics() {
  /tmp/metrics-iter28-tools/bin/grpcurl \
    -plaintext -max-time 3 \
    -import-path internal/proto -proto metrics.proto \
    "$@" 127.0.0.1:3200 metrics.Metrics/UpdateMetrics
}
```

## 1. Батч, gauge и counter

Запустите сервер:

```sh
/tmp/metrics-iter28-server \
  -a 127.0.0.1:8080 -grpc-address 127.0.0.1:3200 -t 127.0.0.0/8 \
  -f /tmp/metrics-iter28-manual/metrics.json -i=-1 -r=false \
  -audit-file /tmp/metrics-iter28-manual/audit.jsonl
```

Отправьте две метрики одним RPC:

```sh
grpc_metrics -H 'x-real-ip: 127.0.0.1' -d \
  '{"metrics":[{"id":"TestGauge","type":"GAUGE","value":12.5},{"id":"TestCounter","type":"COUNTER","delta":"7"}]}'
curl -sS http://127.0.0.1:8080/value/gauge/TestGauge
curl -sS http://127.0.0.1:8080/value/counter/TestCounter
```

Ожидается: RPC возвращает `{}`, HTTP читает `12.5` и `7` из общего хранилища.
Повторите RPC: gauge остаётся `12.5`, counter становится `14`.
В файле аудита на каждый успешный батч добавляется одно событие с обоими именами
и IP соединения `127.0.0.1`.

## 2. Нулевые значения и пустой батч

На сервере из кейса 1 выполните:

```sh
grpc_metrics -H 'x-real-ip: 127.0.0.1' -d \
  '{"metrics":[{"id":"TestGauge","type":"GAUGE","value":0},{"id":"ZeroCounter","type":"COUNTER","delta":"0"}]}'
grpc_metrics -H 'x-real-ip: 127.0.0.1' -d '{"metrics":[]}'
curl -sS http://127.0.0.1:8080/value/gauge/TestGauge
curl -sS http://127.0.0.1:8080/value/counter/ZeroCounter
```

Ожидается: оба RPC успешны; обе прочитанные метрики равны `0`.
Пустой батч не меняет значения метрик.

## 3. Отказ по доверенной подсети

На сервере из кейса 1 отправьте запросы с отсутствующим, неверным, чужим и
неоднозначным IP:

```sh
grpc_metrics -d '{"metrics":[{"id":"TestGauge","value":999}]}'
grpc_metrics -H 'x-real-ip: invalid' -d '{"metrics":[{"id":"TestGauge","value":999}]}'
grpc_metrics -H 'x-real-ip: 203.0.113.1' -d '{"metrics":[{"id":"TestGauge","value":999}]}'
grpc_metrics -H 'x-real-ip: 127.0.0.1' -H 'x-real-ip: 203.0.113.1' \
  -d '{"metrics":[{"id":"TestGauge","value":999}]}'
curl -sS http://127.0.0.1:8080/value/gauge/TestGauge
```

Ожидается: каждый RPC завершается ошибкой `PermissionDenied` и ненулевым кодом
процесса grpcurl. `TestGauge` остаётся `0` после кейса 2; новые события аудита
для отклонённых запросов отсутствуют. HTTP-чтение и `/ping` доступны без metadata.

## 4. Ошибка в одном элементе отклоняет весь батч

```sh
grpc_metrics -H 'x-real-ip: 127.0.0.1' -d \
  '{"metrics":[{"id":"TestGauge","value":999},{"id":"","type":"COUNTER","delta":"1"}]}'
grpc_metrics -H 'x-real-ip: 127.0.0.1' -d \
  '{"metrics":[{"id":"TestGauge","value":"NaN"}]}'
curl -sS http://127.0.0.1:8080/value/gauge/TestGauge
```

Ожидается: `InvalidArgument` в обоих случаях. Первый корректный элемент
не сохраняется; `TestGauge` остаётся `0`, аудит не пополняется.

## 5. Агент отправляет собранные метрики по gRPC

При работающем сервере из кейса 1 запустите в отдельном терминале:

```sh
/tmp/metrics-iter28-agent \
  -a 127.0.0.1:1 -grpc-address 127.0.0.1:3200 -p 1 -r 1 -l 2
```

Через несколько секунд проверьте:

```sh
curl -sS http://127.0.0.1:8080/value/counter/PollCount
curl -sS http://127.0.0.1:8080/value/gauge/Alloc
```

Ожидается: метрики доступны, `PollCount` растёт; в логе сервера есть
`"method":"/metrics.Metrics/UpdateMetrics"` и `"code":"OK"`.
Адрес `-a 127.0.0.1:1` не используется при выбранном gRPC.
IP агент добавляет автоматически, дополнительных флагов для metadata не требуется.

Остановите агент через `Ctrl+C`: он отправляет финальный батч и завершается с кодом `0`.

## 6. Отклонение агента

Остановите сервер и запустите его с подсетью, в которую loopback не входит:

```sh
/tmp/metrics-iter28-server \
  -a 127.0.0.1:8080 -grpc-address 127.0.0.1:3200 -t 192.0.2.0/24 \
  -f /tmp/metrics-iter28-manual/metrics.json -i=-1 -r=false
```

Запустите агент из кейса 5 и подождите несколько отправок.
Ожидается: в логе сервера `PermissionDenied`, чтение `PollCount` возвращает HTTP 404.
После `Ctrl+C` агент сообщает об ошибке финальной отправки `PermissionDenied`
и завершается с кодом `1` (`echo $?` сразу после завершения).

## 7. Пустая trusted_subnet

Остановите агент и сервер. Запустите сервер:

```sh
/tmp/metrics-iter28-server \
  -a 127.0.0.1:8080 -grpc-address 127.0.0.1:3200 -t= \
  -f /tmp/metrics-iter28-manual/metrics.json -i=-1 -r=false
```

```sh
grpc_metrics -d '{"metrics":[{"id":"WithoutIP","value":1}]}'
grpc_metrics -H 'x-real-ip: invalid' -d '{"metrics":[{"id":"InvalidIP","value":2}]}'
curl -sS http://127.0.0.1:8080/value/gauge/WithoutIP
curl -sS http://127.0.0.1:8080/value/gauge/InvalidIP
```

Ожидается: оба RPC успешны, прочитанные значения — `1` и `2`.

## 8. Приоритет JSON, флагов и окружения

Остановите предыдущие процессы. Создайте серверную конфигурацию:

```sh
cat > /tmp/metrics-iter28-manual/server.json <<'JSON'
{
  "address": "127.0.0.1:18080",
  "grpc_address": "127.0.0.1:13200",
  "trusted_subnet": "192.0.2.0/24",
  "restore": false,
  "store_interval": "-1s",
  "store_file": "/tmp/metrics-iter28-manual/metrics.json"
}
JSON
GRPC_ADDRESS=127.0.0.1:3200 TRUSTED_SUBNET=127.0.0.0/8 \
  /tmp/metrics-iter28-server -c /tmp/metrics-iter28-manual/server.json \
  -a 127.0.0.1:8080 -grpc-address 127.0.0.1:13201
```

Ожидается: HTTP доступен на `8080`, gRPC — на `3200`; RPC из кейса 1 успешен.
Флаг переопределил JSON-адрес HTTP, окружение переопределило флаг gRPC и подсеть JSON.

В другом терминале создайте конфигурацию агента:

```sh
cat > /tmp/metrics-iter28-manual/agent.json <<'JSON'
{
  "address": "127.0.0.1:1",
  "grpc_address": "127.0.0.1:13202",
  "report_interval": "200ms",
  "poll_interval": "50ms",
  "rate_limit": 2
}
JSON
GRPC_ADDRESS=127.0.0.1:3200 \
  /tmp/metrics-iter28-agent -c /tmp/metrics-iter28-manual/agent.json \
  -grpc-address 127.0.0.1:13203
```

Ожидается: батчи приходят на `3200`, `PollCount` растёт.
Остановите агент и повторите с пустым окружением и рабочим HTTP-адресом:

```sh
GRPC_ADDRESS= /tmp/metrics-iter28-agent \
  -c /tmp/metrics-iter28-manual/agent.json \
  -grpc-address 127.0.0.1:13203 -a 127.0.0.1:8080
```

Ожидается: агент отправляет HTTP-запросы `/updates/`; в логе сервера появляются
записи `request handled` с этим URI. Пустой `GRPC_ADDRESS` переопределяет файл и флаг.
Для сервера пустой `GRPC_ADDRESS` аналогично отключает gRPC-порт.

## 9. Финальный батч, перезапуск и сохранение файла

При работающем сервере с доверенной loopback-подсетью создайте агент с редкой отправкой:

```sh
cat > /tmp/metrics-iter28-manual/final-agent.json <<'JSON'
{
  "grpc_address": "127.0.0.1:3200",
  "report_interval": "1m",
  "poll_interval": "100ms"
}
JSON
/tmp/metrics-iter28-agent -c /tmp/metrics-iter28-manual/final-agent.json
```

Через 2–3 секунды остановите агент через `Ctrl+C`, не дожидаясь минуты.
Ожидается: финальный RPC успешен; `PollCount` увеличился, последняя `Alloc` доступна.
Остановите сервер через `Ctrl+C` и проверьте итоговый файл:

```sh
python3 -m json.tool /tmp/metrics-iter28-manual/metrics.json
```

Ожидается: файл содержит сохранённые gauge и counter. Перезапустите сервер с восстановлением:

```sh
/tmp/metrics-iter28-server \
  -a 127.0.0.1:8080 -grpc-address 127.0.0.1:3200 -t 127.0.0.0/8 \
  -f /tmp/metrics-iter28-manual/metrics.json -i=-1 -r=true
```

Значения читаются через HTTP без повторной отправки. Дополнительная проверка
переподключения: оставьте периодический агент из кейса 5 работающим, перезапустите
сервер с `-r=true`, затем убедитесь, что `PollCount` продолжил расти.
После завершения проверки остановите агент раньше сервера.

## 10. HTTP по умолчанию и ошибки запуска

При очищенном окружении запустите приложения без gRPC-адреса:

```sh
/tmp/metrics-iter28-server -a 127.0.0.1:8080 \
  -f /tmp/metrics-iter28-manual/metrics.json -i=-1 -r=false
```

```sh
/tmp/metrics-iter28-agent -a 127.0.0.1:8080 -p 1 -r 1
```

Ожидается: метрики поступают по HTTP, gRPC-порт `3200` не открыт.
После остановки обоих приложений проверьте неверный адрес:

```sh
/tmp/metrics-iter28-server -a 127.0.0.1:8080 -grpc-address invalid
```

Ожидается: ошибка инициализации gRPC и код завершения `1`.
Дополнительно при работающем сервере из кейса 1 запустите второй с тем же gRPC-портом
и свободным HTTP-портом: он завершается с ошибкой привязки порта.
Обратный сценарий — занятый HTTP-порт и свободный gRPC-порт — также завершается
с ошибкой и освобождает gRPC-порт второго процесса.

## 11. IPv6

При доступном IPv6 loopback запустите:

```sh
/tmp/metrics-iter28-server -a '[::1]:8081' -grpc-address '[::1]:3201' -t '::1/128' \
  -f /tmp/metrics-iter28-manual/ipv6.json -i=-1 -r=false
```

```sh
/tmp/metrics-iter28-tools/bin/grpcurl \
  -plaintext -max-time 3 -import-path internal/proto -proto metrics.proto \
  -H 'x-real-ip: ::1' -d '{"metrics":[{"id":"IPv6Gauge","value":1}]}' \
  '[::1]:3201' metrics.Metrics/UpdateMetrics
/tmp/metrics-iter28-agent -grpc-address '[::1]:3201' -p 1 -r 1
```

Ожидается: RPC и агент успешно отправляют метрики. Замена metadata на
`x-real-ip: 127.0.0.1` даёт `PermissionDenied` для IPv6-подсети.

## Автоматические проверки

```sh
go test -race ./...
go vet ./...
go build ./cmd/agent ./cmd/server
```

Тесты покрывают конфигурацию, protobuf-батчи, проверку metadata, ошибки,
параллельную отправку, финальную доставку и согласованную остановку транспортов.
Сквозная проверка собранных бинарников выполнена с файловым хранилищем.
Отдельная PostgreSQL не поднималась: SQL-код не менялся, gRPC использует
существующий `UpdateMetrics` выбранного хранилища. Внешний набор автотестов курса
не запускался; согласованный прогон включает локальные тесты, vet, сборку
и сквозную проверку бинарников.
