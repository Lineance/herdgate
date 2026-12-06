# herdgate

个人 agent 的调度与分发层:在 herdr-core 之上,把 **timer / webhook / 手动** 三种触发
收敛到唯一的 dispatch 入口,以"任务即文件夹"的方式管理定时/触发式任务。

规格(完整语义、边界取舍):[spec/herdgate-spec.md](spec/herdgate-spec.md)

## 架构一页

```
触发                     herdgate(Go,常驻)              执行
systemd timer(哑闹钟) ──┐
webhook(脚本/集成)  ────┼─→ POST /task/<名> → dispatch 状态机
手动(CLI)           ────┘        ↓ 占位符注入 {dir}{workspace}{outcome}
                                    hc run --bg --cwd <workspace> <模板> <prompt>
                                        ↓
                                 herdr 持久终端(app 实时监控)
```

- 任务定义层(`<root>/<任务>/{prompt.md, task.toml, trigger/}`)与
  工作层(`[paths].workspace`)解耦:同步根只放轻量定义文件,高频写在本地盘。
- agent/harness/模型由 **herdr 原生模板系统**管理(独立于 hub),hub 只引用模板名。
- hub 无状态:任务注册表就是文件系统,一切现读。

## 构建

```bash
go build -o herdgate .
# 嵌入式设备(如树莓派)交叉编译:
GOOS=linux GOARCH=arm64 go build -o herdgate-linux-arm64 .
```

## 配置(gate.toml)

缺省路径 `~/.config/herdgate/gate.toml`,全部字段有缺省值
(roots 缺省在 `~/herdgate/{cloud,local}`,下方为部署示例):

```toml
[listen]
addr = "127.0.0.1:8090"          # 只绑回环
token = "<随机串>"                # 写操作鉴权;留空 = 不鉴权
template = "default"              # 缺省 herdr 模板

[roots]
paths = ["/srv/herdgate/cloud", "/srv/herdgate/local"]

[herdr]
hc = "/usr/local/bin/hc"

[systemd]
scope = "user"
unit_prefix = "herd-task-"
```

## 使用

```bash
herdgate serve                     # 常驻:启动时 reconcile 一次,然后开 HTTP API
herdgate reconcile                 # 新建/修改定时任务后:对齐 systemd timers
herdgate dispatch 日报 "重点看成本" # 手动触发一次
herdgate status                    # 任务 + timers 总览
herdgate health                    # 探针
```

## 任务定义示例(同步根:多端可建可改)

```toml
# <cloud 根>/日报/task.toml
[paths]
workspace = "<local 根>/日报/"       # 高频写在本地盘,零同步开销
outcome   = "<cloud 根>/日报/outcome/" # 产物回同步根,多端直接看

[schedule]
oncalendar = ["Mon..Fri *-*-* 09:00:00"]            # systemd OnCalendar 完整语义
```

```markdown
<!-- prompt.md:纯正文 -->
检查系统容器状态,生成中文日报。
```

触发:`herdgate reconcile`(注册 timer)→ 到点哑闹钟 curl hub → agent 在
workspace 干活 → 产物写 outcome → 多端直接看。

## 脚本触发(可选)

`<任务>/trigger/xx.sh` + task.toml 数组表 → hub 生成独立 timer 跑脚本;脚本有
事就自己 POST 回 hub(输出契约见规格 §4.7):

```toml
[[trigger]]
script = "xx.sh"
oncalendar = "*-*-* *:00/15:00"
timeout = "30s"
```

注意:TOML 表头里的点号是嵌套语法,节名必须用 `[[trigger]]` 数组表 + `script`
字段表达文件名,不要写 `[trigger.xx.sh]`。

## 开发

```bash
gofmt -w . && go vet ./... && golangci-lint run && go test ./...
```

约定:注释英文且单行;commit 英文且单行;每功能一 commit。
