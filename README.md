# Портал (рабочее название): проба основ

Корпоративный мессенджер: чаты, вложения, звонки, запись с дословным текстом. Отдельный продукт, с MINDI не связан.
Результаты пробы: [docs/otchet-proby.md](docs/otchet-proby.md). Лицензии: [docs/reestr-licenzij.md](docs/reestr-licenzij.md).

## Устройство (блоки)
Каждый блок владеет своими таблицами и общается с другими только через интерфейс.

| Папка | Блок |
|---|---|
| server/internal/auth | вход, пароли, сеансы, защита от перебора |
| server/internal/chat | чаты, участники, сообщения, доставка в реальном времени; интерфейсы `Membership`, `Poster` |
| server/internal/files | вложения (доступ только участникам чата) |
| server/internal/calls | пропуска в звонки LiveKit (только участникам чата) |
| server/internal/recording | уведомление о записи, дословный текст; интерфейс `Transcriber` (можно заменить) |
| server/internal/audit | журнал действий и отказов |
| server/internal/store | база (SQLite в пробе; для больших клиентов — PostgreSQL) |
| server/internal/httpx | только перевод HTTP-запросов в вызовы блоков, логики нет |
| web/ | веб-клиент (PWA), тексты в web/i18n/{en,de,uk,ru}.json |
| transcriber/ | faster-whisper, отдельная программа |
| run/ | файлы запуска для Windows и Linux |
| tests/e2e.mjs | проверка в настоящем браузере |

## Запуск на Windows (готовый архив)
Архив `portal-proba-windows.zip` лежит в файлах проекта (portal/proba). Распакуйте его, например, в `D:\PORTAL`.

1. Откройте PowerShell в этой папке и создайте первого пользователя (программа спросит пароль, минимум 10 знаков):
```
.\bin\portal.exe adduser -data data -login anna -name "Anna Keller"
```
2. Создайте второго пользователя, чтобы было с кем переписываться:
```
.\bin\portal.exe adduser -data data -login ben -name "Ben Fischer"
```
3. Запустите:
```
.\start-windows.bat
```
4. Откройте в браузере http://localhost:8080 и войдите. Второго пользователя откройте в другом браузере или в окне «инкогнито».

Текст записи с вашей моделью: скопируйте `transcriber.bat.example` в `transcriber.bat`, впишите путь к папке с моделью и перезапустите.

## Сборка из исходников
Нужен Go 1.26+. В папке server:
```
go build -o ../run/bin/portal ./cmd/portal
```
Для Windows: `GOOS=windows go build -o ../run/bin/portal.exe ./cmd/portal`. LiveKit собирается из github.com/livekit/livekit-server (тег v1.14.1) командой `go build ./cmd/server`.

## Проверки
- Тесты блоков: `cd server && go test ./...`
- Браузер: `node tests/e2e.mjs http://127.0.0.1:8080` (нужен Playwright и пользователи anna, ben, clara с паролем из PORTAL_TEST_PASSWORD)
- Нагрузка: `server/cmd/loadtest` (пользователи load1…loadN)
