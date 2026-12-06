# herdgate 规格文档

> 基于 herdr-core 的定时/触发式个人 agent —— 调度与分发层完整规格
> 状态:v0.9(2026-12-07)——最小 token 校验、无防御性设计、最简实现
> 运行环境:任意 Linux 主机 + systemd(用户单元)+ herdr-core;作者部署于 Raspberry Pi OS(arm64)

---

## 1. 目标与非目标

### 目标
- 在既有 herdr-core 之上,提供 **timer / webhook / 手动** 三种触发方式,统一收敛到 hub 的单一 dispatch 入口
- **任务即文件夹**:定义层(prompt.md / task.toml / trigger/)与工作层([paths].workspace)物理分离
- hub 同时是 **schedule 的声明式对齐器**:task.toml 的 OnCalendar 由 hub 翻译成 systemd 用户 timer 单元并管理其生命周期
- **agent/harness/模型与 hub 解耦**:由 herdr 原生模板系统管理(独立层);hub 只引用模板名
- **极简只读 Web dashboard**:已注册 timers、agent 状态与 uptime、近期 dispatch 事件
- 轻量:单 Go 静态二进制,常驻内存目标 < 30 MB,零轮询;任务定义变更靠一次性 reconcile 生效

### 非目标(v1 明确不做)
- 任务队列 / 失败重试(触发到达即派发;运行中再触发 → 忽略)
- 多用户 / 多 token
- 结果推送通知(手机通知等,留给后续)
- 重型 dashboard(编辑、图表、告警配置、历史持久化——v1 仅只读展示)
- 任务执行历史数据库(观察走 herdr 终端记录 + journal)
- 输入文件随行(远端任务见 §9;本机任务 {dir} 天然可用)

---

## 2. 系统角色总览

```
触发层(全部是系统机制,hub 只补系统没有的"网络入口")
  ① systemd *.timer   定时            → ExecStart: curl POST /task/<名>
  ③ webhook           外部/多端/手动   → 直接 POST /task/<名>
              ↓ 全部汇入唯一执行入口
hub dispatch(task 名):
  读 task.toml + prompt.md → hc run --bg --cwd <workspace> <模板> <prompt>
              ↓
herdr-core 持久终端(手机/桌面 herdr app 实时监控,可 attach 接管)
```

| 组件 | 职责 | 不管什么 |
|---|---|---|
| systemd timer | 到点发一个 curl 给 hub(**触发**) | 不读配置、不执行、不懂 hc |
| hub | webhook 入口;schedule→timer 的注册对齐;**dispatch 唯一实现**;终端 TTL 清理 | 不轮询、不自制调度器、不碰同步盘内部 |
| herdr-core | 持久终端、手机/桌面实时监控 | 不做调度 |
| 同步盘 | 任务根目录的存取与多端视图(任意方案:oCIS/Syncthing/网盘挂载) | 不感知 agent |
| agent(模板) | 在任务 workspace 里干活 | 不派生子 agent(约定) |

### 关键不变量
1. **执行面唯一入口** = hub 的 `POST /task/<name>`;直接敲 `hc run` 仅作调试逃生舱
2. **控制面生效时机 = reconcile 命令**(hub 启动自动一次 + 手动/远程触发),无常驻文件监视;prompt.md 与工作层改动零动作(dispatch 时现读)
3. **文件系统 = 任务注册表**,hub 不维护任何自有任务状态(无状态 hub)
4. **systemd 只当哑闹钟**:单元内容由 hub 生成,人手不改
5. **hub 与网盘挂载解耦**:任务根只是可配置路径;同步根未挂载时被自动跳过,本地任务不受影响

---

## 3. 任务定义

### 3.1 任务根(可配置,位置即同步语义)

| 根目录(默认值) | 语义 | 多端可见 |
|---|---|---|
| `~/herdgate/cloud/<任务>/` | **同步型**:放任意同步盘挂载点,多端可见可编辑 | ✅ |
| `~/herdgate/local/<任务>/` | **本地型**:仅本机,无同步开销 | ❌ |

- 两个根路径在 hub 配置中可改(`[roots]`),可增删(数组,不限于两个)
- **位置即语义**:放哪个根 = 该任务是否需要同步,task.toml 中不重复声明
- 根未挂载/不存在 → Discover 自动跳过,本地任务不受影响

### 3.2 任务 = 文件夹

```
<root>/<任务名>/                    定义层:轻,只有小文件(同步根下多端秒同步)
  ├─ prompt.md       必需。纯 prompt 正文(无 frontmatter),dispatch 时现读
  ├─ task.toml       可选。含 [paths] 与调度/模式/终端配置
  ├─ trigger/        可选。触发脚本目录:每个脚本绑定本任务(见 §4.7)
  └─ (用户可丢输入文件于此,agent 经 {dir} 占位符读取)

工作层(路径由 [paths] 配置,与定义层解耦):
  workspace = 配置路径(缺省 <root>/<任务名>/workspace/)   ← agent 的 cwd,高频写全在这里
  outcome   = 配置路径(缺省 = workspace)                  ← 最终产物;想多端看结果就指回 cloud 根

分离的收益:同步根只承载轻量定义文件,agent 高频写零同步盘/FUSE 开销;位置即抽象——
多端拍任务/改任务 → 本地 workspace 无开销运行 → 产物回同步根。
```

### 3.3 task.toml schema(全部字段可选)

```toml
template = "default"                   # 可选;herdr 模板名(缺省用 gate.toml 的 template)

[paths]                             # 工作层与产物层的实际路径(缺省见 §3.2)
workspace = ""                      # 缺省 = <任务>/workspace/(定义夹原地)
outcome   = ""                      # 缺省 = workspace(产物就地;指回同步根则多端可见)

[schedule]                          # 整节缺省 = 不注册 timer,纯 webhook/手动
oncalendar = [                      # systemd OnCalendar 日历表达式,数组 = 多时间点
  "Mon *-*-* 08:00:00",             # 每周一 早8点
  "Fri *-*-* 17:30:00",
]                                   # 支持完整语义:星期/区间/列表/步进/月份等
persistent = true                   # 默认 true:关机错过的时间点,开机补跑一次

[run]
mode = "fresh"                      # fresh(默认)| append(见下方 --continue 说明)

[terminal]
ttl = "forever"                     # 定稿:forever(默认,终端即执行历史)| rm(派发时带 hc run --rm,结束即删)| <时长>(TTL 惰性清理)

[[trigger]]                         # 可选;数组表,一个元素 = trigger/ 下一个脚本
script = "pr.sh"                    # trigger/ 下的脚本文件名
oncalendar = "*-*-* *:00/15:00"     # 该脚本的执行计划(生成独立 timer)
timeout = "30s"                     # 脚本执行超时(systemd TimeoutStartSec)
```

- `mode`:
  - `fresh`(默认):新开会话;同名终端在跑 → 本次触发**忽略**并记日志
  - `append`:派发时模板命令追加 `--continue`(恢复该 cwd 最近会话,新任务作为继续消息);同名终端在跑 → 同样忽略
  - 依赖:模板 command 的 agent CLI 需支持 `--continue`(pi/claude 原生);不支持可改模板
- `oncalendar` 语法 = systemd 官方日历表达式,文档见 `systemd.time(7)`;**不引入 5 段 cron 翻译**
- `[[trigger]]` 用数组表而非 `[trigger.<脚本名>]`:**规避 TOML 点号 = 嵌套表的陷阱**(`[trigger.pr.sh]` 会静默解析成嵌套表导致脚本名丢失),手写安全
- `[[trigger]]` 节对应的脚本不存在 → 不调度(仅可手动运行),hub 告警一次

### 3.4 命名规则
- 任务名 = 文件夹名,同时也是 herdr 终端名与 webhook 路由地址
- **跨根全局唯一**:两根出现同名 → hub 告警并将两者**同时禁用**(路由拒绝 409),改名后恢复
- 合法字符:herdr 终端名允许的字符集(字母/数字/连字符;URL 路由需要,禁止空格与 `/`)

---

## 4. hub 规格

### 4.1 hub 配置文件(gate.toml)

默认路径:`~/.config/herdgate/gate.toml`(可用 `-config` 覆盖)

```toml
[listen]
addr = "127.0.0.1:8090"             # 只绑回环;对外暴露(反代/隧道)由部署者自行开启
token = "<随机串>"                   # 写操作需 X-Token 头或持久 hubtoken cookie;GET 与 dashboard 只读免鉴权
template = "default"                   # 默认 herdr 模板名

[roots]
paths = ["/srv/herdgate/cloud", "/srv/herdgate/local"]

[herdr]
hc = "/usr/local/bin/hc"

[systemd]
scope = "user"
unit_prefix = "herd-task-"
```

### 4.2 HTTP API

写操作(POST /task/<名>、POST /reconcile、POST /agents/<名>/rm)需 `X-Token` 头或 dashboard 写入的持久 `hubtoken` cookie 匹配 gate.toml 的 token;GET 与 dashboard 只读免鉴权。错误统一 JSON `{"error": "..."}`。

| 方法 | 路径 | 行为 | 成功响应 |
|---|---|---|---|
| POST | `/task/<name>` | **dispatch 唯一入口**(见 4.4);body 可选 `{"message":"..."}` | `202` JSON |
| GET | `/tasks` | 现扫两根:列出 name、路径、schedule、mode、template、running | `200` JSON 数组 |
| POST | `/reconcile` | 手动触发一次 schedule 对齐(新建/修改定时任务后跑一次) | `200` 对齐结果摘要 |
| POST | `/agents/<name>/rm` | 清理 finished 终端(等价 `hc rm <name>`) | `200` JSON |
| GET | `/health` | 存活探针 | `200` |
| GET | `/` 与 `/ui` | 极简只读 dashboard(见 4.6) | `200` HTML |

### 4.3 dispatch 状态机(核心逻辑,唯一实现)

```
dispatch(name, message?):
  1. 定位任务:扫描 roots → <root>/<name>/prompt.md
     不存在 → 404 {"error":"task not found"}
  2. 终端状态:hc ls 查存在性;在跑时用 OSC 7501 状态细化(hc get)
     ├─ 不存在 / finished / idle → 按模式派发(fresh 新会话 / append 模板命令带 --continue 恢复会话)
     ├─ 在跑(working/blocked/error)→ 忽略并记日志(两种模式一致)→ 202 {dispatched:false}
     └─ blocked 额外:dashboard 标记"需人工"
  3. 解析 task.toml(失败 → 告警日志 + 全默认值,不阻塞派发)
  4. 计算 paths:dir=<root>/<name>;workspace=paths.workspace 或 <dir>/workspace/;
     outcome=paths.outcome 或 workspace;mkdir -p workspace(与 outcome 若不同)
  5. 读 prompt.md;组装首条消息:模板 instructions + prompt(+ message,fresh 模式),
     并替换占位符 {dir} {workspace} {outcome} → 实际路径
  6. hc run --bg --name <name> --cwd <workspace> <template> "<首条消息>"
```

- 并发模型:无锁、无队列。同名互斥由 `mode=fresh 的忽略规则` 保证;不同任务允许并行
- prompt.md 在第 5 步一次读取并使用,不缓存(hub 无状态原则)

### 4.4 控制面:schedule → systemd 用户单元(reconcile)

**触发时机(无常驻监视,一次性)**
- hub 启动:全量对齐一次
- `herdgate reconcile`(本机命令)或 `POST /reconcile`(远程/快捷指令):手动触发一次对齐
- 新建/修改定时任务后:跑一次 reconcile 即可(daemon-reload 幂等,多次无害)

**reconcile 算法(声明式对齐)**

```
期望集合 = 扫描 roots → 所有含 [schedule] 节的合法任务
         + 所有 [[trigger]] 节且 trigger/<script> 存在的合法条目
现有集合 = systemctl --user list-units 'herd-task-*.timer' (含 enabled 状态)

对 每个期望 schedule 任务:
  单元不存在 或 OnCalendar/persistent 与 toml 不一致
    → 写 herd-task-<名>.service + herd-task-<名>.timer → daemon-reload → enable --now
对 每个期望脚本触发:
  → 写 herd-task-<名>-trig-<脚本>.service/.timer → daemon-reload → enable --now
对 现有中不属于期望的(任务删除/去 schedule/脚本删除):
  → disable --now → 删单元文件 → daemon-reload
重名禁用的任务:视为不期望(摘除单元),告警日志
```

**生成单元模板**(用户级,`~/.config/systemd/user/`)

`herd-task-<名>.service`:
```ini
[Unit]
Description=herdgate task: <名>
[Service]
Type=oneshot
ExecStart=/usr/bin/curl -s -X POST -H "X-Token: <token>" \
  -o /dev/null -w "%{http_code}" \
  http://127.0.0.1:8090/task/<名>
```

`herd-task-<名>.timer`:
```ini
[Unit]
Description=herdgate schedule: <名>
[Timer]
OnCalendar=<task.toml 的 oncalendar 项,一项一行对应一个 OnCalendar=>
Persistent=<task.toml persistent,默认 true>
[Install]
WantedBy=timers.target
```

脚本触发单元 `herd-task-<名>-trig-<脚本>.service`:
```ini
[Unit]
Description=herdgate trigger: <名>/<脚本>
[Service]
Type=oneshot
ExecStart=<脚本绝对路径>
TimeoutStartSec=<task.toml timeout,若设置>
```
- reconcile 时对纳管脚本 `chmod +x`(幂等)——同步盘/WebDAV 上传不保留可执行位

- 前置条件(部署时一次性):`loginctl enable-linger <user>`(用户单元开机生效)
- hub 进程本身:`~/.config/systemd/user/herdgate.service`(Restart=always,用户级与上述一致)

### 4.5 变更生效时机(无常驻文件监视)

| 变更 | 生效方式 |
|---|---|
| prompt.md / workspace 内任意内容 | **即时**:dispatch 现读,与 reconcile 无关 |
| task.toml 新增/修改 schedule 或 trigger | 跑一次 `herdgate reconcile`(或 POST /reconcile)→ timer 生效 |
| 删除任务/去 schedule | 同上(孤儿 timer 被摘除) |
| hub 重启 | 启动时自动全量对齐 |

### 4.6 只读 Web dashboard(极简)

- 路由:`GET /` 与 `GET /ui` → 同一页;Go `html/template` 内嵌,零前端依赖、零构建步骤
- 只读展示三类信息:
  1. **Timers**:任务名、OnCalendar 表达式、下次触发时间(来源:`systemctl --user list-timers 'herd-task-*'`)、persistent 标记
  2. **Agents**(每次刷新实时查询 herdr,不缓存):
     - 基础:`hc ls --all --json` → name / state(live/finished)/ started / labels
     - 增强:对 live 终端逐个 `hc get <t> --json` → OSC 7501 真实状态(idle/working/done/blocked/error)、foreground.cwd
     - 展示:名称、状态徽章(live+working=🔄 / live+blocked=⚠️需人工 / finished)、uptime(started 推算)、cwd、labels
     - 性能:每终端一次子进程调用;个人规模终端数少可忽略;未来可切 `connect` socket API 免子进程
  3. **近期 dispatch 事件**:内存环形缓冲(最近 100 条:时间、任务、来源、结果)
- 刷新:页头手动刷新按钮(无自动刷新/长轮询/WebSocket);响应带 `Cache-Control: no-store`,浏览器永不陈旧缓存
- 鉴权:dashboard 只读免鉴权(服务仅监听 127.0.0.1);写操作走 X-Token 头或持久 `hubtoken` cookie(输入一次,400 天上限)
- 移动端:viewport 自适应;宽表格横向滚动;输入框 16px(避免 iOS 聚焦缩放)
- 明确非目标:不做编辑、图表、历史持久化(每次刷新实时查询来源)
- 事件来源标记(调用方自报,信息性):timer 单元固定 `timer`(hub 生成的 curl 自带 X-Source: timer);CLI 固定 `manual`;HTTP 缺省 `webhook`

### 4.7 脚本触发(trigger/ 目录)

任务的 `trigger/` 目录下每个脚本 = 一个可调度的触发器。**绑定关系由目录结构表达**:脚本在哪个任务夹下,就服务哪个任务,无需绑定配置。

**声明**:调度配置写在 task.toml 的 `[[trigger]]` 数组表(配置与内容分离原则一致);`trigger/` 下存在脚本但无对应数组条目 → 不调度(仅可手动运行),hub 告警一次。

**执行模型**:systemd timer 到点 → **直接运行脚本**(hub 不参与执行)→ 脚本自行判断 → 有事件则自行 curl hub:

**脚本输出契约**(任意语言):
```bash
#!/bin/bash
new=$(curl -sf api.github.com/repos/me/x/pulls | jq length) || exit 1
old=$(cat /tmp/prcount 2>/dev/null || echo 0)
if [ "$new" -gt "$old" ]; then
  echo $new > /tmp/prcount
  curl -s -X POST -H "X-Token: $TOKEN" -H "X-Source: $0" \
       -H "Content-Type: application/json" \
       -d '{"message":"发现新 PR,请检查并汇总"}' \
       http://127.0.0.1:8090/task/pr-review
fi
```

- 有事件:脚本自行 POST `/task/<本任务>`(JSON `{"message": "..."}`,走标准 dispatch;X-Token 从 gate.toml 读取)
- 无事件:静默退出 0
- 非零退出:错误进 journal;systemd `TimeoutStartSec` 强杀超时脚本
- **触发语义保留在本地**:脚本只负责"决定要不要派活",派活目标可经任务的 `on=` 声明指到远端(见 §9)——决策面本地,执行面远端,职责正交

**实现细节**
- 生成单元:`herd-task-<名>-trig-<脚本>.service/.timer`(用户级,与 schedule 单元同一 reconcile 管理)
- reconcile 时对纳管脚本 `chmod +x`(幂等)——同步盘/WebDAV 上传不保留可执行位
- 长驻型触发(如订阅消息队列/文件推送):写成常驻脚本 + 普通 systemd service(逐事件 curl hub)即可,无需 hub 内置;仅当性能敏感到脚本无法胜任时,才升级为 hub 内置类型(发版级决策)

### 4.8 CLI(同一二进制,API 的薄层)

`herdgate` 一个二进制两种形态:`serve` = 常驻服务(systemd ExecStart 用它);其余子命令 = 对 HTTP API 的薄层调用(读 gate.toml 拿 addr/token,**无任何自有逻辑**——服务端新增能力自动获得 CLI):

| 命令 | 等价 API |
|---|---|
| `herdgate serve` | 启动常驻服务(systemd 用) |
| `herdgate reconcile` | POST /reconcile |
| `herdgate dispatch <名> [消息]` | POST /task/<名>(message 可选) |
| `herdgate status` | GET /tasks + `systemctl --user list-timers 'herd-task-*'` 渲染 timer 表 |
| `herdgate health` | GET /health |

手动触发任务的最短路径:`herdgate dispatch 日报`(替代 curl)。CLI 派发的事件来源固定标记 `manual`。

---

## 5. agent / harness / 模型层(herdr 模板,独立于 hub)

- **agent/harness/模型的选择由 herdr 原生模板系统管理**(`~/.config/herdr-core/templates/<名>.md`),与 hub 完全解耦:hub 只知道模板名,不知道命令、模型、env
- 模板 frontmatter:`name`、`description`、`command`(含启动二进制、模型参数与所需 env 接线)
- 换模型/换 harness(如 codex)= 改模板或加新模板,**hub 与 task.toml 零改动**
- task.toml `template` 字段(可选)引用模板名;缺省用 gate.toml `template`;`<任务>/template.md` 任务级覆盖(优先级最高,reconcile 注册为 `task-<名>` 模板)
- agent 行为约定(写入模板 instructions,仅两三条,其余靠 agent 常识;路径经 {dir}/{workspace}/{outcome} 占位符由 hub 注入):
  - 输入文件在 {dir}(用户可能从手机丢进来);工作与中间产物在 {workspace};最终产物写 {outcome}
  - 完成或卡住时直接结束回合(hub 经终端状态检测感知),不向自身派发新任务;不派生子 agent
  - 重 I/O 操作:全部在 {workspace} 内进行(它通常指向本地盘,无同步开销),只把最终产物写 {outcome}
- 终端命名 = 任务名;终端的 herdr 记录 = 该任务的执行历史
- 未来能力预留(herdr 原生,规格不实现):`--on <machine>` 多机派发(task.toml 可加 on 字段,hub dispatch 时透传)、`connect`/`schema` 原生 OpenRPC API(hub 性能敏感时可弃 CLI 直连 socket)

---

## 6. 任务定义变更 → 生效时机总表

| 变更 | Webhook/手动执行 | schedule 执行(timer) |
|---|---|---|
| 新建任务(prompt.md [+task.toml]) | 即时可 dispatch(现读) | 需跑一次 reconcile 注册 timer |
| 修改 prompt.md | 即时(现读) | 即时(现读) |
| 修改 task.toml 的 schedule/trigger | 即时(mode 等) | 需 reconcile |
| 删除任务 | dispatch 404(若曾注册 timer → reconcile 摘除) | |
| 跨根重名 | reconcile 时告警 + 双双禁用(dispatch 409) | |

reconcile = hub 启动自动一次 + `herdgate reconcile` / `POST /reconcile` 手动。

---

## 7. 边界情况与既定取舍

| 情况 | 行为 | 取舍说明 |
|---|---|---|
| timer 到点但 hub 已死 | curl 失败,**该次任务丢失**(journal 留痕) | v1 接受;hub 由 systemd Restart=always 保护,死亡窗口秒级 |
| Pi 关机错过 schedule | timer Persistent=true → 开机补跑一次 | 对周/日粒度是语义需要 |
| 任务在跑时文件夹被同步盘删除 | agent 继续跑完(cwd 已消失,可能报错自然结束);无重试 | 已知边界,接受 |
| herdr core 挂了 | dispatch 报错记日志;hub 尝试 `hc server start` 拉起一次,失败则告警;core 挂期间其终端靠 herdr 恢复机制(keep/OSC 7577)存活 | 拉起失败才升级为人工;终端不丢 |
| task.toml 语法错误 | 告警 + 该任务按默认值照跑(prompt 是意图主体) | 配置是修饰 |
| 触发风暴(连发) | 同任务忽略;不同任务并行,无全局上限(v1;个人规模低频使用可承受) | |

---

## 8. 部署清单(实现后)

1. 构建 herdgate → `/usr/local/bin/herdgate`(嵌入式设备可 GOOS=linux GOARCH=arm64 交叉编译)
2. `gate.toml` 写入 roots/listen/template
3. 注册 herdr 模板 `~/.config/herdr-core/templates/<名>.md`(§5,command 含 agent CLI 与模型参数)
4. 用户级单元 `herdgate.service`(Restart=always)
5. `loginctl enable-linger <user>`
6. 对外暴露(可选):任意隧道/反代,如 `tailscale serve --bg --https=8448 http://127.0.0.1:8090`(端口可调)
7. 首个任务:建文件夹 + prompt.md → `POST /task/<名>` 验证 → 视需要加 `[schedule]`

---

## 9. 分布式执行(v2 预留,设计定稿)

**原则**:决策面(触发)始终在本地 Pi;执行面(路径 + agent 会话)可声明到远端机器。
herdr 联邦(`hc machine add` + `--on`)承担机器互通,hub 只透传。

### task.toml 新增(v2)
```
on = "bigbox"    # 缺省 = 本地;声明 workspace/outcome 所在机器与执行机器
```

### dispatch 改造(共两处)
1. hc run 透传 `--on <machine>`
2. 远端 mkdir:`hc exec --on <machine> -- mkdir -p <workspace>`(替代本地 mkdir)

### 触发面不变
timer(本地哑闹钟)、webhook、trigger 脚本(本地执行)全部不变。
脚本只负责"决定要不要派活",派活目标可经 on= 指到远端——决策面留在常开的
Pi,执行面在远端,职责正交。

### 输入随行:不做(定稿)
约定:远端任务的输入由远端环境自行解决(如远端自挂同一同步盘);
{dir} 仅对本机任务有输入语义。hub 不搬文件。

### 前提(部署面,非代码)
远端机器安装 herdr-core 且 core 常驻(linger/systemd 自启)——herdr 原生能力。
