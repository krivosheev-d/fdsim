# fdsim — Field Device Simulator

`fdsim` — легковесный симулятор полевых устройств (ПЛК, умных датчиков и технологических объектов управления), написанный на Go.

Проект предназначен для двух основных задач:
1. **Тестирование шлюзов сбора телеметрии и SCADA-систем** — генерация разнообразных детерминированных и стохастических сигналов (синусоиды, пилы, меандр, случайные ступеньки, шум) с отдачей по промышленным протоколам.
2. **Моделирование физических объектов управления** — развертывание на одноплатных компьютерах (например, Raspberry Pi) для стендовой отладки реальных ПЛК и настройки ПИД-регуляторов (модели печей, емкостей, гидроцилиндров с транспортным запаздыванием и нелинейностями).

## Архитектура

Система разделена на три независимых слоя, взаимодействующих через потокобезопасную память (`Process Image`):

* **Math Layer (`internal/mathlayer`)** — выполняет циклический расчет каналов (`Scan Cycle`) в отдельной горутине с компенсацией дрейфа таймера (в каждый блок передается фактический шаг времени `dt`). Каждый канал представляет собой конвейер (`pipeline`), где выход одного математического блока подается на вход следующего.
* **Process Image (`internal/processimage`)** — промежуточная индексированная память на базе слайсов `[]float64` и `sync.RWMutex`. Хранит два массива состояний для каждого канала: `inputs` (пишет сеть, читает математика) и `outputs` (пишет математика, читает сеть). Поддерживает согласованное пакетное чтение и запись за одну блокировку.
* **Transport Layer (`internal/transport`)** — независимые серверы промышленных протоколов. Связывают адреса/теги протокола с `input` или `output` конкретных каналов через конфигурационные привязки (`bindings`). На данный момент реализован **Modbus TCP**.

## Быстрый старт

### Требования
* Go 1.25 или выше

### Сборка и запуск
```bash
git clone https://github.com
cd fdsim
go mod tidy
go run main.go -config configs/device.json
```

Для запуска тестов с проверкой на гонки данных:
```bash
go test -race -cover ./...
```

## Конфигурация (`device.json`)

Конфигурация состоит из трех секций:
* `device` — общие параметры устройства (`id` и период цикла сканирования `scan_cycle_ms`).
* `channels` — список каналов, их начальных значений `initial_value` и цепочек математических блоков.
* `transports` — список активных сетевых драйверов и привязок (`bindings`).

Все параметры блоков и драйверов проходят строгую валидацию при старте приложения (неизвестные поля в JSON отклоняются).

### Пример конфигурации
```json
{
  "device": {
    "id": "plc_01",
    "scan_cycle_ms": 100
  },
  "channels": [
    {
      "id": "ch_sine_sensor",
      "type": "pipeline",
      "initial_value": 20.0,
      "blocks": [
        { "type": "sine", "config": { "amplitude": 5.0, "period_sec": 10.0, "phase_deg": 0 } },
        { "type": "noise", "config": { "max_deviation": 0.15 } },
        { "type": "clamp", "config": { "min": 0.0, "max": 100.0 } }
      ]
    },
    {
      "id": "ch_furnace",
      "type": "pipeline",
      "initial_value": 0.0,
      "blocks": [
        { "type": "clamp", "config": { "min": 0.0, "max": 100.0 } },
        { "type": "linear_scale", "config": { "factor": 3.5, "offset": 20.0 } },
        { "type": "delay", "config": { "delay_sec": 2.0, "initial_value": 20.0 } },
        { "type": "inertia", "config": { "time_constant_sec": 10.0, "initial_value": 20.0 } },
        { "type": "noise", "config": { "max_deviation": 0.2 } }
      ]
    }
  ],
  "transports": [
    {
      "type": "modbus",
      "config": {
        "address": "0.0.0.0:5020",
        "unit_id": 1,
        "byte_order": "ABCD",
        "bindings": [
          { "channel_id": "ch_sine_sensor", "target": "output", "register_type": "holding", "address": 0, "data_type": "float32", "access": "ro" },
          { "channel_id": "ch_sine_sensor", "target": "input",  "register_type": "holding", "address": 0, "data_type": "float32", "access": "wo" },
          { "channel_id": "ch_furnace",     "target": "input",  "register_type": "holding", "address": 2, "data_type": "float32", "access": "rw" },
          { "channel_id": "ch_furnace",     "target": "output", "register_type": "holding", "address": 4, "data_type": "float32", "access": "ro" }
        ]
      }
    }
  ]
}
```

## Справочник математических блоков

Каждый блок принимает скалярное значение `input` от предыдущего звена (или от входа канала) и возвращает преобразованное значение.

### Базовые блоки

| Тип (`type`) | Описание | Параметры `config` |
| :--- | :--- | :--- |
| `sine` | Синусоидальный сигнал, суммируемый с `input`. | `amplitude` (float), `period_sec` (float > 0), `phase_deg` (float, опц.) |
| `noise` | Равномерный случайный шум в диапазоне `[-max_deviation; +max_deviation]`. | `max_deviation` (float >= 0) |
| `clamp` | Ограничение сигнала снизу и сверху. | `min` (float), `max` (float >= min) |
| `linear_scale` | Линейное масштабирование по формуле `input * factor + offset`. | `factor` (float), `offset` (float) |
| `inertia` | Апериодическое звено 1-го порядка (PT1). Плавно приближает выход к входу с постоянной времени `T`. | `time_constant_sec` (float > 0), `initial_value` (float, опц.) |

### Генераторы и динамические блоки

| Тип (`type`) | Описание | Параметры `config` |
| :--- | :--- | :--- |
| `sawtooth` | Униполярный пилообразный сигнал `[0..amplitude]`, суммируемый с `input`. | `amplitude` (float), `period_sec` (float > 0), `phase_deg` (float, опц.), `symmetry` (float `[0..1]`, по умолч. `1.0`: `1.0` — нарастающая, `0.0` — спадающая, `0.5` — треугольник) |
| `square` | Генератор прямоугольных импульсов. Если `duty_cycle` не задан, работает в режиме ШИМ, воспринимая `input` как заполнение `0..100%`. | `amplitude` (float), `period_sec` (float > 0), `phase_deg` (float, опц.), `duty_cycle` (float `[0..1]`, опц.) |
| `random_steps` | Ступенчатый сигнал со случайным уровнем и случайным временем удержания, суммируемый с `input`. | `min_value` (float), `max_value` (float), `min_hold_sec` (float > 0), `max_hold_sec` (float >= min_hold_sec) |
| `delay` | Звено чистого транспортного запаздывания на базе кольцевого буфера. | `delay_sec` (float >= 0), `initial_value` (float, опц.) |
| `actuator` | Модель исполнительного механизма (гидроцилиндра / привода) с линейной скоростью перемещения и механическими упорами. | `speed_per_sec` (float > 0), `initial_value` (float, опц.), `min` (float, опц.), `max` (float, опц.) |

## Сетевой слой: Modbus TCP

### Параметры драйвера
* `address` — адрес и порт прослушивания (например, `"0.0.0.0:5020"`).
* `unit_id` — идентификатор ведомого устройства (по умолчанию `1`).
* `byte_order` — порядок байт и слов для 32-битных типов: `"ABCD"` (Big-Endian, по умолчанию), `"CDAB"` (Word-Swapped), `"DCBA"` (Little-Endian), `"BADC"`. Может быть переопределен на уровне отдельного биндинга.

### Параметры привязки (`bindings`)
* `channel_id` — идентификатор канала из секции `channels`.
* `target` — точка подключения: `"output"` (по умолчанию) или `"input"`.
* `register_type` — банк памяти Modbus: `"holding"` (функции `0x03`, `0x06`, `0x10`, по умолчанию) или `"input"` (функция `0x04`, только чтение).
* `address` — начальный адрес регистра (`0..65535`).
* `data_type` — тип данных: `"uint16"` (1 регистр), `"int16"` (1 регистр), `"float32"` (2 регистра).
* `access` — права доступа: `"ro"` (только чтение), `"rw"` (чтение и запись), `"wo"` (только запись). Запись разрешена только при `target: "input"`.

## Лицензия

Проект распространяется под лицензией MIT. Подробности в файле [LICENSE](LICENSE).
