# Реестр лицензий пробы (1 января 2027)

Проверено инструментами по факту сборки (go-licenses для Go, package.json для JavaScript, метаданные пакетов для Python), а не по описаниям на сайтах.

## Сервер «Портал» (наш код, Go)
| Компонент | Лицензия |
|---|---|
| modernc.org/sqlite, libc, mathutil, memory (база SQLite без компилятора C) | BSD-3-Clause |
| github.com/coder/websocket (живые соединения) | ISC |
| golang.org/x/crypto (Argon2id для паролей), golang.org/x/sys | BSD-3-Clause |
| github.com/google/uuid, remyoudompheng/bigfft | BSD-3-Clause |
| github.com/dustin/go-humanize | MIT |

Итог: только MIT/BSD/ISC. Копилефта нет.

## LiveKit server v1.14.1 (звонки)
Сам сервер: Apache-2.0. Зависимости: 33 Apache-2.0, 70 MIT, 27 BSD-3, 4 BSD-2 и **5 MPL-2.0** (hashicorp: go-cleanhttp, go-retryablehttp, go-version, golang-lru, golang-lru/v2).

**Риск (небольшой):** MPL-2.0 это слабый копилефт на уровне отдельных файлов. Его можно использовать в коммерческом продукте и не раскрывать свой код; обязанность одна: если мы изменим сами эти файлы, изменения надо опубликовать. Мы их не меняем. Строго по правилу «только MIT/Apache/BSD/ISC» это исключение, решение за вами.

Инструмент нагрузки livekit-cli: Apache-2.0 (только для проверки, в продукт не входит).

## Веб-клиент (в браузере)
| Компонент | Лицензия |
|---|---|
| livekit-client 2.26.3, @livekit/protocol, @livekit/mutex | Apache-2.0 |
| @livekit/track-processors 0.9.1 (размытие фона) | Apache-2.0 |
| @mediapipe/tasks-vision 0.10.14 + модель selfie_segmenter | Apache-2.0 |
| rxjs | Apache-2.0 |
| @bufbuild/protobuf | Apache-2.0 и BSD-3 |
| webrtc-adapter | BSD-3-Clause |
| jose, events, loglevel, sdp, sdp-transform, typed-emitter, machina | MIT |
| tslib | 0BSD |
| esbuild (сборщик, в продукт не входит) | MIT |

Все файлы лежат на нашем сервере (папка web/vendor): клиент ничего не грузит из интернета.

## Текст записи (faster-whisper, Python)
| Компонент | Лицензия |
|---|---|
| faster-whisper 1.2.1, ctranslate2, onnxruntime | MIT |
| модели Whisper (OpenAI), конвертация Systran | MIT |
| huggingface_hub, tokenizers, hf-xet, flatbuffers | Apache-2.0 |
| numpy, protobuf, click, fsspec, idna, httpx2 | BSD / MIT |
| tqdm | MPL-2.0 и MIT |
| **av (PyAV) 15.1** | BSD-3-Clause, **но внутри лежат библиотеки FFmpeg (LGPL)** |

**Риск:** PyAV несёт готовые библиотеки FFmpeg под LGPL. LGPL разрешает подключать их как отдельные файлы, не раскрывая наш код, но это копилефт-семейство. Варианты: оставить (обычная практика), или позже заменить декодер звука. Решение за вами.

Замечание: свежий PyAV 19 несовместим с faster-whisper 1.2.1 (ошибка `metadata_errors`), нужен `av<16`. Записано в transcriber/requirements.txt.

## Почему не OpenIM и не JuggleIM
- OpenIM server (Apache-2.0) обязательно требует MongoDB (SSPL, не свободная), MinIO (AGPL-3.0), Kafka, Redis, etcd и около 10 своих служб.
- JuggleIM (Apache-2.0) требует MySQL (GPL-2.0) или MongoDB (SSPL) и тянет облачные библиотеки Alibaba, Qiniu, Firebase.
Решение Андрея: всё своё.
