# LogicMap

LogicMap 把 Go 源码中的条件、循环和返回值整理成可核对的业务步骤。默认从 HTTP 方法和路径出发，定位 Go 入口函数，沿普通调用、客户端封装和 gRPC 服务注册追踪到另一个仓库的具体实现。准备修改服务方法时，也可以从 Redis Key 或前缀、数据库表、字段、gRPC 方法或 Go 函数反查受影响的 HTTP API，在桌面端展开调用路径，或用 CLI 导出结果。

[快速开始](#快速开始) · [AI 分析](#ai-分析) · [API 目录](#api-目录) · [反查 HTTP API](#反查-http-api) · [多仓库工作区](#多仓库工作区) · [追踪 gRPC 调用链](#从入口追踪跨仓库调用) · [业务流程](#业务流程图) · [数据库查询](#数据库查询) · [实现逻辑](#从实现中读出业务规则) · [gRPC 缓存](#下游仓库没有检出时) · [桌面应用](#桌面应用) · [浏览器预览](#浏览器预览)

| 想回答的问题 | CLI 命令 | 桌面端入口 |
| --- | --- | --- |
| 这个接口在哪里注册，接收哪些字段？ | `api show POST /orders` | API 目录 → API 详情 |
| 订单请求经过哪些服务，最后返回什么？ | `api trace POST /orders -flow` | 追踪调用链 → 业务流程 |
| 哪些条件会让订单提前返回？ | `api trace POST /orders -logic` | 追踪调用链 → 实现逻辑 |
| 入口还调用了哪些函数？ | `api trace POST /orders` | 追踪调用链 → 调用树 |
| 哪些仓库引用了这个包？ | `workspace` | 仓库依赖 → 展开导入路径 |
| 这个请求最终由哪个服务处理？ | `api trace POST /路径 -rpc '*'` | API 详情 → 追踪调用链 → gRPC |
| 修改一个服务方法会影响哪些 HTTP 接口？ | `api callers -rpc Inventory.Reserve` | 工作区 → 反查 API |
| 这个条件成立后会走哪条分支？ | `analyze -func 函数名` | 函数图 → 节点详情 |

默认静态分析均在本机完成，无需模型密钥，不编译、运行或上传所选项目，默认不下载依赖。显式启用依赖下载会通过本机 Go 配置拉取指定版本。可选 AI 功能会将圈选证据发送至所选模型服务。离线 HTML 支持导入工作区索引和函数分析报告。交互式调用链追踪需要桌面应用。

## 快速开始

仅使用 CLI 需要 Go 1.27.4 或更高版本。以下命令以 macOS / Linux 为例。

```sh
git clone https://github.com/chowyu12/logicmap.git
cd logicmap
go build -trimpath -o bin/logicmap .
./bin/logicmap
./bin/logicmap api show POST /orders
./bin/logicmap api trace POST /orders
```

不带参数时，CLI 列出当前目录的 HTTP 接口。运行 `api show POST /orders`，可以核对示例接口的三个源码位置。

| 证据 | 源码位置 | 说明 |
| --- | --- | --- |
| 接口定义 | [orders.api 第 7 行](examples/http/orders.api#L7) | 声明响应类型 `OrderResult`，字段 `result` 为字符串 |
| 路由注册 | [orders.go 第 14 行](examples/http/orders.go#L14) | 标准库 `ServeMux` 将 `POST /orders` 绑定到 `api.Submit` |
| 处理函数 | [orders.go 第 17 行](examples/http/orders.go#L17-L20) | `(*API).Submit` 调用 `CreateOrder` 并写入响应 |

`api trace POST /orders` 的输出包含以下片段。

```text
#0 [0] examples/http/orders.go:17 (*API).Submit
#1 [0] sample/order.go:23 CreateOrder
#0 L18 → #1 [go]
```

第三行表示入口函数在第 18 行调用了节点 `#1`。`?` 标记未能静态定位的调用，例如示例中的 `Services.ValidateUser` 缺少具体实现。这个示例只有普通 Go 调用，使用 `-rpc '*'` 会找不到匹配路径。要验证 HTTP 到 gRPC 的完整链路，请运行[跨仓库测试](#从入口追踪跨仓库调用)。

在桌面端打开 **LogicMap 仓库根目录**，搜索 `POST /orders` 并点击「追踪调用链」。选择「全部调用」即可查看同一条路径。只打开 `sample/` 时，工作区只包含业务函数，HTTP 注册文件位于另一个目录。

### 从接口下钻到函数分支

```sh
./bin/logicmap analyze sample
```

```text
order.go:23  CreateOrder  (11 节点)
order.go:39  CancelOrder  (7 节点)
order.go:49  PayOrder  (7 节点)
order.go:59  DeductStock  (6 节点)
```

看一下创建订单时的一个分支。**库存不足时，订单还会保存吗？**

```sh
./bin/logicmap analyze -func CreateOrder sample/order.go
```

在 [CreateOrder 的第 28–36 行](sample/order.go#L28-L36)，两条优惠券路径都会进入库存判断。第 31 行的条件是 `!s.LockStock()`，因此「是」表示锁定失败。该分支直接返回「库存不足」，不会执行保存订单或发布事件。

```mermaid
flowchart TD
    coupon{"L28 · s.HasCoupon()"} -->|是| apply["L29 · s.ApplyCoupon()"]
    coupon -->|否| stock{"L31 · !s.LockStock()"}
    apply --> stock
    stock -->|是| fail["L32 · 返回库存不足"]
    stock -->|否| save["L34 · s.SaveOrder()"]
    save --> publish["L35 · s.PublishEvent()"]
    publish --> done["L36 · 返回订单创建成功"]
```

上图节选自示例逻辑。要查看完整流程，可在桌面端切换到「函数」并搜索 `CreateOrder`，或将[函数分析报告](#命令行)导入浏览器。

## API 目录

在桌面端同时打开网关、生成客户端和服务端所在的目录。工作区默认显示 API 目录，支持按仓库和 HTTP 方法筛选，也可搜索路径、分组、描述、处理函数和请求响应类型。点开接口后选择「追踪调用链」，可直接查看下游 gRPC 的注册点和具体实现。选择「入口函数图」可单独查看处理函数的分支。

下面以分散在三个目录的服务为例。请将路径和接口名换成项目实际值。选项放在目录前，路径参数使用注册时的模板。

```sh
./bin/logicmap api list ./gateway ./contracts ./services
./bin/logicmap api search orders ./gateway ./contracts ./services
./bin/logicmap api show POST /v1/orders ./gateway ./contracts ./services
./bin/logicmap api trace POST /v1/orders -rpc '*' ./gateway ./contracts ./services
./bin/logicmap api trace POST /v1/orders -rpc Inventory.Reserve ./gateway ./contracts ./services
./bin/logicmap api trace POST /v1/orders -json ./gateway ./contracts ./services > calls.json
```

- `api list` 和 `api search` 的 `#N` 为本次索引的仓库编号。同一方法和路径出现多次时，保持相同目录集合，使用 `-repo N` 指定入口仓库。下游查找仍覆盖全部目录。
- `api trace` 默认输出调用图。加 `-rpc '*'` 只显示匹配到的 gRPC 路径；没有匹配时请去掉该选项查看普通调用和未解析项。加 `-json` 可导出含 `API` 入口信息的完整图，不能与 `-rpc` 同用。
- 支持 `HandleFunc`、`Handle`、常见大写 HTTP 动词注册、静态 `Group` 前缀，以及含 `Method`、`Path`、`Handler` 的路由结构体和同次注册的 `WithPrefix` 选项。未指定方法的标准库路由显示为 `ANY`。
- 从常见的 `.api` 声明中提取分组、说明、请求和响应类型及第一层字段。按仓库、模块、方法、完整路径和处理函数合并 Go 注册与声明，兼容生成函数附加 `Handler` 后缀。没有契约信息时仅显示可确认的注册和入口。
- 静态扫描无法确认实际挂载和部署状态。动态路径可能被跳过，匿名函数、动态绑定或只有声明的接口会标为待确认。包含接口描述和字段注释的索引也可能涉及内部信息。
- 本地运行 `go test -count=1 ./internal/analysis -run TestHTTPThroughGRPC -v` 可验证从 HTTP 路由到客户端封装、gRPC 注册和服务实现的完整链路。测试仓库由测试程序临时创建。

## AI 分析

默认只运行静态分析。桌面端打开 API 的「追踪调用链 → AI 分析」，选择业务流程、调用链缺口、源码问答或 Git 变更影响。函数反查结果中展开「查看 SQL 与筛选条件」，选择具体路径后点击「AI 解读 SQL」。在预览中展开每条证据，确认适合发送后再分析。重新扫描发现证据变化时需再次预览。

CLI 首选已登录的本机 Codex CLI。以下示例中的目录、路由和函数要换成自己的目标。加 `-ai-preview` 仅输出本地证据与指纹，不启动模型。去掉这个参数将启用模型分析。可以加 `-ai-check <预览的 Key>` 限定同一次证据快照。

```sh
logicmap api trace POST /orders -ai flow -ai-preview ./workspace
logicmap api trace POST /orders -ai flow ./workspace
logicmap api trace POST /orders -ai gaps ./workspace
logicmap api trace POST /orders -ai ask -question '哪些条件会跳过库存查询？' ./workspace
logicmap api trace POST /orders -ai impact ./workspace
logicmap api callers -func '(*Store).Load' -sql-table orders ./workspace
logicmap api callers -func '(*Store).Load' -sql-table orders -ai sql -ai-path 1 -json ./workspace
```

- **模型接入与缓存**　默认使用 `codex exec`，在临时目录下启用只读、临时会话，禁用搜索、子代理、记忆读取和 shell 工具。需要支持这些选项的新版 CLI。可用 `LOGICMAP_CODEX` 或下方配置的 `CodexPath` 指定可执行文件绝对路径。默认模型跟随 CLI，可用 `-ai-model` 指定。缓存按提供方、模型参数、提示词、问题及圈选证据区分，位于系统用户缓存目录的 `logicmap/ai`。默认模型切换后可选「忽略缓存」或加 `-ai-refresh`。
- **业务流程**　从入口、阶段、并发任务与汇合点、RPC 和数据访问证据归纳执行步骤。点击引用可核对源码位置。
- **动态 SQL**　序号对应当前筛选条件下的原始路径，从 1 开始。片段缺少表名时，在本机结合当前调用链、查询构造函数和已有分支模板补全。可展开「上下文还原」核对字段、筛选条件、触发分支与源码行，并对照 AI 原始片段。不会执行 SQL。
- **调用链缺口**　按未解析调用点检索工作区同名定义，让模型核对参数、接收者和上下文。候选不会自动加入静态图。
- **源码问答**　以当前 API 为范围，按问题中的符号、表、字段或资源补充调用路径和局部源码。独立问答，不附加之前的聊天记录。
- **Git 影响**　比较本地 HEAD 与工作区，检查当前调用图中已跟踪 Go 函数的变更。包含已暂存和未暂存内容。未跟踪文件、整个删除的函数、调用图外的声明及其他 API 不在此模式覆盖范围内。

### AI SQL 片段如何核对

- 同一条路径的筛选、关联、排序和分页片段会回到对应的查询模板。先分页取 ID 再回表时，主筛选应放在内层。当前表与历史表、分组与未分组计数分别列出。
- 同一封装函数收到不同表名实参时，只在相同仓库、路由和函数链内，根据调用行和已确认的表参数位置查找。能唯一匹配的其他调用点单列路径编号，不合并两边的条件。如果用 `-sql-table` 限定了表组，其他组可能已被筛掉，可去掉该选项后重新选择路径。
- CLI 文本直接展示还原结果。JSON 保留 `Answer.Items[].SQL` 原片段，`Recovery.Paths[]` 按分支提供 `Index`、`Site`、`Guard`、`Tables`、`Columns`、`Filters`、`SQL`。命中模型缓存时也会重新计算本地还原结果，无需再次提交源码。
- 结果属于静态候选。方括号表示可选片段，双花括号表示动态内容，问号表示未绑定的参数。同一个筛选字段可能有多个互斥来源。缺乏依据、表名冲突或实参无法唯一定位时保留警告。

### OpenAI 兼容接口

在 App 选择 OpenAI 兼容 API 或 CLI 使用 `-ai-provider openai`。配置文件位于 `~/.config/logicmap/ai.json`，建议权限为 `0600`。以下是本机 Chat Completions 服务示例。

```json
{"BaseURL":"http://127.0.0.1:8000/v1","Model":"local-model"}
```

按需通过环境变量 `LOGICMAP_AI_API_KEY` 或文件字段 `APIKey` 提供凭据。可用 `LOGICMAP_AI_BASE_URL` 和 `LOGICMAP_AI_MODEL` 覆盖文件配置。覆盖地址时需重新通过环境变量提供密钥。只接受 HTTPS 或本机回环 HTTP，不跟随重定向。模型需要返回符合提示词的 JSON。

**数据边界**　本机 Codex 仍会向其模型服务发送内容。输入包含问题、相对路径、静态图摘要、SQL 或局部源码，敏感字段和普通字符串会尝试遮盖，无法保证消除全部业务常量。请仅使用已获授权的服务。AI 分析不加载部署快照、不连接集群、不拉取依赖。JSON 中的 `Input.Partial` 提示证据截取，`Answer.Items[].Refs` 对应 `Input.Evidence[].ID`。引用编号校验不能证明语义正确，结果只作为推断，保留静态图作为核对依据。

## 反查 HTTP API

### 交互式反向依赖图

在 App 的「反查 API」选择目标，查询后点击节点高亮上下游。可搜索路由、方法或资源，按读写筛选，展开图下方的路径核对原始仓库、Go 函数、gRPC 注册和操作行。CLI 加 `-flow-html` 可导出同一张离线图，不能和 `-json` 同用。

```sh
logicmap api callers -table orders -flow-html ./workspace > table.html
logicmap api callers -table orders -column status -flow-html ./workspace > column.html
logicmap api callers -redis-key 'orders:latest' -flow-html ./workspace > key.html
logicmap api callers -redis-prefix 'orders:' -flow-html ./workspace > prefix.html
logicmap api callers -rpc Inventory.Reserve -flow-html ./workspace > rpc.html
logicmap api callers -func CreateOrder -flow-html . > function.html
```

- 相同 HTTP 方法和路径共用入口。按调用的 gRPC 序列、访问函数、资源和操作合并业务路径，同一 Go 模块的多个工作副本可共享节点。原始路径在详情中分别保留。节点数字是业务路径数。
- 数据库按目标表或字段的用途分类。例如只出现在 UPDATE 筛选条件里的字段属于读取。Redis 展示命令、键和过期策略。读写兼有的操作同时出现在「读取」和「写入」筛选中。
- gRPC 和函数反查根据目标实现和确定的 Go 调用收集可识别的 SQL、Redis 操作，在 JSON 的 `Matches[].Effects` 中保留位置。遇到下一次 RPC 停止。分支可能只在部分请求中执行。仅定位到客户端、动态 SQL 无法解析等情况下，缺少证据的路径标为「读写未确认」。
- 图基于静态分析，不需要部署或集群数据。导出文件包含本地路径和源码分析结果，分享前请检查。

### 从 SQL 执行函数反查调用方

函数参数被传给 SQL 执行方法时，反查会沿调用点回溯构造语句的代码。以下示例中的函数名和路径需要换成工作区里的声明位置。

```sh
logicmap api callers -func '(*Store).Load' -file db/store.go -flow-html ./workspace > queries.html
logicmap api callers -func '(*Store).Load' -sql-table orders ./workspace
logicmap api callers -func '(*Store).Load' -json ./workspace > queries.json
```

App 或离线图中先按表名或 API 筛选表组，再点表名切换调用链。展开「查看 SQL 与筛选条件」查看查询字段、关联条件、排序分页和 SQL。点击入口或数据库节点，可从原始路径查看 gRPC 实现、调用方传参行及执行位置。

- 按 SQL 调用点回溯，每个调用点优先保留可确认的短路径。联表查询可以出现在多个组，组内 API 数按方法和路径去重。JSON 中 `TableGroups[].Paths` 是 `Matches` 的零基下标，`Matches[].Query` 保存表、字段、筛选条件、`SQL`、`SQLKind` 及证据。可选的 `-sql-table` 精确筛选一个表组。
- 支持字符串拼接、格式化、字符串构造器、列表参数、跨函数传参和部分生成模型。源码 SQL 保留原占位符。静态模板可能含条件分支。示例 SQL 会注明筛选假设，`?` 表示未绑定的值。结构重建中的方括号表示可选片段，双花括号表示待确认内容。
- 遇到多返回值、常量列表循环或封装的查询构造函数时，分析器按调用位置追踪传入的表名和实际使用的返回值。可以区分的历史表、分页和联合查询分支会分别展示。App 和离线图默认展开匹配当前表的分支，CLI 文本逐条列出分支。
- JSON 的 `Matches[].Query.Branches[]` 包含分支条件 `Guard`、表 `Tables`、字段 `Columns`、筛选条件 `Filters` 和语句 `SQL`。外层表和字段是候选合集，具体查询请按分支查看。无法静态判断的参数和可选条件仍需结合请求确认。
- 动态分表和未确认的表单独展示。分析不执行 SQL，不访问部署或集群。未识别的筛选条件不代表无条件查询。导出可能包含源码里的 SQL 常量，分享前请检查。

### 按 Redis Key 或前缀反查

```bash
logicmap api callers -redis-key 'orders:latest' ./gateway ./services
logicmap api callers -redis-prefix 'orders:' -access read ./workspace
logicmap api callers -redis-prefix 'orders:' -access write -json ./workspace
```

桌面端打开「反查 API」，选择「Redis Key」或「Redis 前缀」，也可以从业务流程图的 Redis 节点发起查询。精确匹配和前缀匹配都区分大小写，前缀不需要加星号。展开结果可查看 HTTP 入口、Go 调用、途经的 gRPC 服务及实现、Redis 操作行和可定位的客户端实现。

- 同一入口的多次访问分别展示，按路由注册去重统计 API 数。每个命中点给出一条可达路径，优先选择确定路径。GET、MGET、HGET 等归为读取，SET、DEL、EXPIRE 等归为写入，GETDEL、INCR 等在两种筛选中均可见。
- 过期策略按调用点展示。例如 `SET` 传入 `7 * 24 * time.Hour` 显示 7 天，普通 GET 不改变过期时间。静态分析不连接 Redis，无法获知当前剩余 TTL。裸数字不假设时间单位。
- 支持常量、字符串拼接、常见 Sprintf 模板、顺序 WriteString、循环 append 组装的批量键和单返回值的键生成函数。按调用位置向上追踪最多十层参数，包括跨仓库函数和一元 gRPC 请求中可定位的结构体字段。动态模板以 `{…}` 标识未知部分，匹配时列为候选。前缀查询需要已知开头。纯运行时键、复杂分支赋值、自定义命令、脚本及运行时键改写可能遗漏或误判。JSON 的 `Matches[].Redis` 包含键、命令、读写标记、过期参数、策略和调用位置。
- 仅由分隔符和未知值组成的模板不参与匹配。空值回退、配置缺失时的默认值会说明适用条件。CLI 和 App 均展示未确定键的命令、位置和可识别的配置项名。JSON 中查看 `RedisIssues` 和 `Matches[].Redis.Evidence`。LogicMap 不连接 Redis。

### 从配置项追踪 Redis Key

```bash
logicmap api callers -redis-config orders.cache.key -config-env test ./workspace
logicmap api callers -redis-key 'orders:latest' -config ./snapshot.json ./workspace
logicmap api callers -redis-prefix 'orders:' -config-env test -config https://config.example.org/snapshots/orders.json -json ./workspace
```

桌面端在「反查 API」中选择「Redis 配置项」，输入配置项名和环境。也可以从「查看未确定的 Redis 键」直接反查。三种 Redis 查询都可以选择本地配置文件或输入 HTTPS 快照地址。结果中的 `Redis.Configs` 记录配置项、命名空间、环境、来源和状态。即使没有明文值，也可以按配置项追踪调用路径。

- 默认按访问代码所属 Go 模块查找根目录的 config、app、settings 系列文件、properties 和 .env，以及 config、configs、etc、conf 目录的 YAML、JSON、properties 和 .env 文件。支持嵌套字符串、点分键名、简单的 `key=value`、Go 映射下标、GetString 和 os.Getenv 调用。不会读取进程环境中的业务变量。
- 通过 `-config-env test` 区分 `app_test.yaml`、`application-test.yml`、`.env.test` 等环境文件。同一优先级有冲突时保留未确定状态。优先匹配模块、命名空间、指定环境。配置缺失时才使用能静态识别的代码默认值。动态版本号等仍显示为 `{…}`。
- 可以使用配置中心的 `configurations` 快照或含 `list` 键值对的 JSON 导出。只在明确指定 HTTPS 地址时执行一次 GET，不跟随重定向，不向服务发送项目源码和搜索目标。请勿在地址内携带凭据。需要认证时，可通过已有授权工具导出只含必要配置项的快照。单个文件上限 2 MiB。
- 多模块快照使用以下格式。模块名对应 go.mod，命名空间从配置对象的初始化语句推断，例如 `Options: client.GetConfig("orders")`。未指定模块的普通外部文件适用于整个查询工作区，跨模块同名配置建议显式限定模块。

```json
{"sources":[{"module":"example.org/worker","env":"test","namespace":"orders","configurations":{"orders.cache.key":"orders:latest"}}]}
```

可以将多模块快照保存在系统用户配置目录下的 `com.chowyu12.logicmap/redis/test.json`（macOS 用户配置目录为 `~/Library/Application Support`）。仅在指定对应环境且没有手动提供来源时加载，条目必须声明模块和环境。快照代表导出时的值，配置变更后需重新导出。脱敏值、冲突值和未替换的占位符不会当作真实 Key。

### 按 Apollo 配置项反查 HTTP API

在「反查 API」选择「Apollo 配置项」，输入完整键名或以 `*` 结尾的前缀。也可以从业务流程图的分表节点点「按配置项反查 API」，自动带入命名空间和键前缀。清空命名空间可同时查询其他命名空间中的同名键。

```sh
logicmap api callers -apollo 'routing.*' ./gateway ./backend
logicmap api callers -apollo 'routing.*' -namespace orders -config-env stage -json ./workspace
logicmap api callers -apollo routing.east ./workspace
logicmap api callers -apollo 'routing.*' -flow-html ./workspace > apollo-flow.html
```

App 反查结果默认展示交互图。CLI 用 `-flow-html` 导出同一张图，在浏览器中离线打开。可按命名空间、读取、写入或仅配置筛选。点击节点高亮相关路径，在下方逐层展开原始调用链、仓库、源码位置和 SQL 证据。再次点击取消选择。导出文件含本地路径与分析结果，分享前请检查。

图中按 HTTP 方法和路径合并入口。相同的 gRPC 调用序列、配置来源及数据库操作合并展示，保留原始记录。直调和经其他服务转调分开，筛选条件不同的查询也分开。`SELECT … FOR UPDATE` 标为锁定读，更新单列为写入。连线表达静态依赖，不能证明运行时执行顺序或实际命中。

- 仅读取本地源码、模块配置和 Go 缓存。无需连接 Apollo。环境参数用于核对配置文件来源，不会排除源码中尚未找到对应文件的依赖。
- 回溯 HTTP 入口、Go 调用和 gRPC 注册，展示配置读取位置、键匹配规则、转换函数和使用位置。初始化读取与请求时使用分开标注。支持静态键、命名空间映射、前缀遍历和可追踪的分表映射。
- 表名经配置选出并传入模型时，继续展示已识别的查询、筛选、写入字段和 SQL 位置。只关联有数据流依据的表操作。即使没有关联到 SQL，也保留已识别的配置读取。
- `MatchedAPIs` 按注册入口计数，`DistinctRoutes` 按方法和路径去重，`Matches` 按命中位置返回静态路径。每个命中点优先保留可确认的短路径，多个仓库或不同数据库操作可以产生多条记录。JSON 中 `Apollo.Before` 是路径里使用配置的节点下标（从 0 开始）。
- 精确键命中前缀读取时标为候选。配置订阅或前缀规则不能证明某个具体键已发布。反射、动态键、未解析调用与缺失依赖可能造成遗漏。不能从静态路径断定请求实际执行了 SQL。

### 按数据库表或字段反查

在桌面工作区打开「反查 API」→「数据库表 / 字段」，输入表名，按需填写字段名、选择读取或写入。也可以在业务流程图的数据库节点点击「按表反查 API」。展开结果可核对仓库、HTTP 入口、gRPC 服务注册、实现函数、模型、数据库客户端和 SQL 调用行。没有跨服务调用的路径直接显示 Go 调用。

```bash
./bin/logicmap api callers -table orders ./gateway ./services
./bin/logicmap api callers -table orders -column amount -access read ./gateway ./services
./bin/logicmap api callers -table orders -column amount -access write -json ./gateway ./services
```

整表按语句区分查询、新增、更新、删除。按字段查询时，投影、筛选、排序、关联、计算等属于读取，插入列和赋值目标属于写入。例如 `UPDATE orders SET amount = amount + 1 WHERE id = ?` 对 `amount` 既读又写，对 `id` 只读。删除行算表写入，不推断每一列都被赋值。

结果中的 `MatchedAPIs` 按入口计数，跨仓库同名路由分别保留。同一入口可以有多条 `Matches`，每条展示到一个访问位置的代表路径，`Access` 包含操作、读写方向、字段用途及调用位置。通配列和多表中归属不明的字段会标为候选。

分析只读取源码，支持常见 MySQL 语句、可静态还原的字符串与部分模型查询封装。动态表名、运行时拼接的字段、未识别的 ORM、缺失的服务源码或未解析的调用都可能造成遗漏。没有命中仅表示没有找到可追踪的 HTTP 路径，不覆盖定时任务或离线作业。

### 用订单示例验证反查

在仓库根目录运行以下命令，查看哪些 HTTP 接口会调用 [CreateOrder](sample/order.go#L23)。

```sh
./bin/logicmap api callers -func CreateOrder .
```

输出中的一条路径如下。沿着箭头从 HTTP 入口读到目标函数，`[0]` 表示第一个根目录，`L18` 表示上一节点所在文件的调用行。点击 [orders.go 第 18 行](examples/http/orders.go#L18) 可以核对这次调用。

```text
POST /orders [repo 0]
  (*API).Submit [0] examples/http/orders.go:17
    ↓ L18 go
  CreateOrder [0] sample/order.go:23
```

如果只需要接口清单，可用 `jq` 将 JSON 结果转成三列，依次为 HTTP 方法、路径、是否包含候选步骤。

```sh
./bin/logicmap api callers -func CreateOrder -json . |
  jq -r '.Matches[] | [.Method, .Path, .Candidate] | @tsv'
```

### 按 gRPC 方法还是按实现函数查？

以[反向依赖测试](internal/analysis/callers_test.go)为例，四个 HTTP 入口通过 `demo.Catalog.Read` 调用 `(*Executor).Read`，另一个入口 `GET /local` 直接调用该 Go 方法。

| 准备修改的代码 | 查询参数 | 测试中命中的入口 |
| --- | --- | --- |
| gRPC 契约 | `-rpc demo.Catalog.Read` | 4 个经过该 RPC 的入口 |
| 服务端实现 | `-func '(*Executor).Read'` | 5 个入口，包含 `GET /local` |
| 实现内部的持久化函数 | `-func persist` | 同样 5 个入口 |

运行 `go test -count=1 ./internal/analysis -run '^TestCallers$' -v` 可复现这组断言。测试会创建临时仓库。在自己的项目中，请将网关、生成客户端所在的契约仓库和服务实现一起加入工作区，并替换下列方法名和目录。

```sh
./bin/logicmap api callers -rpc demo.Catalog.Read ./gateway ./contracts ./services
./bin/logicmap api callers -func '(*Executor).Read' -json ./gateway ./contracts ./services
```

- 按 gRPC 方法查时，使用服务描述中的完整服务名加方法名，也支持工作区内唯一的 `Service.Method`。直接用 Go 调用同一个服务端函数不会算作该 RPC。缺少服务注册时，仍可查到已识别的客户端调用，路径末端会标明实现未解析。
- 按函数查时，普通 Go 调用和经过 gRPC 的调用都会纳入。遇到重名，可用 `-root 0 -file internal/store/order.go -line 42` 限定根目录编号、相对路径和声明行。桌面端可直接在函数图点「反查 API」，自动携带位置。
- 桌面端在工作区点「反查 API」输入查询目标，或在正向调用链选择服务端实现，按 gRPC 或函数反查。点击命中的 HTTP 接口展开调用点、候选步骤和源码位置。

### 如何判断结果是否完整

分析器一次遍历所有已解析 HTTP 入口可达的函数，再沿调用关系反向搜索。每个命中入口展示一条最短路径，优先选择不含候选步骤的路径。共用处理函数的多个路由会分别列出。反查不受正向追踪深度和节点数限制。

`-json` 的 `Matches` 包含各入口的 `Nodes` 和 `Edges`。当已识别 RPC 但无法定位服务端时，最后一条边的 `To` 为 `-1`。报告中的 `MissingEntries` 和 `Gaps` 分别统计整个工作区未解析的 HTTP 入口和可达函数中的未解析调用。动态路由、运行时注入和缺失依赖可能导致漏报，零命中不能排除运行时依赖。

## 多仓库工作区

用 `workspace` 扫描一个包含多个仓库的父目录，也可以同时传入分散的目录。下列示例可在本仓库中直接运行。

```sh
./bin/logicmap workspace .
./bin/logicmap workspace -json internal sample > workspace.json
./bin/logicmap analyze -func CreateOrder internal sample
```

| 命令 | 输出 | 使用建议 |
| --- | --- | --- |
| `workspace -json` | 根目录、仓库、模块、包、文件、符号位置和跨仓库导入关系 | 大目录先建索引。索引不含完整源码，但包含内部命名和路径 |
| `analyze -json` | 匹配文件的完整源码、函数节点和连线 | 对目标文件或小范围目录生成可离线查看的流程图 |

- 根目录按规范路径排序，重复或被父目录覆盖的输入只扫描一次。工作区内遇到 `.git` 目录或文件就建立仓库边界，支持嵌套仓库和 Git worktree。没有 Git 标记的 Go 文件按所选根目录归组。只在所选范围内发现仓库和模块。
- 每个 `go.mod` 都建立模块边界。仓库允许包含多个模块，同名模块的不同检出目录独立显示。生成文件按 Go 标准生成标记识别，计入总数，默认在函数搜索中隐藏。
- `Links` 按 Go 源码的 `import` 路径与本地模块下的包路径精确匹配。展开依赖可查看 `Imports`。多个仓库提供同一包时保留所有外部候选并标记 `Ambiguous`。当前仓库本身提供该包时不建立外部连线。工作区依赖列表不解析 `go.work`、`replace`、构建标签和运行时 RPC 路由。
- `Repositories[].Root` 引用 `Roots`，`Files[].Repo` 和 `Links[].From/To` 引用 `Repositories`。数组下标从 0 开始，只在本次索引内有效。文件和模块目录均相对所属根目录。

## 从入口追踪跨仓库调用

以下路径来自 [HTTP 入口测试](internal/analysis/api_test.go)和[三个临时仓库的测试代码](internal/analysis/trace_test.go)。路由组前缀 `/v2` 与相对路径 `/read` 合并为 `POST /v2/read`。入口通过接口调用客户端封装，服务端注册的 `Executor` 接收请求，再调用 `persist`。同一工作区里还有同名的 `Other.Read`，它不会被当成 `Catalog.Read` 的实现。

```mermaid
flowchart LR
    subgraph caller["调用方仓库"]
        HTTP["POST /v2/read"] --> A["Entry"]
        A --> B["handler.run"]
        B -.->|接口候选| C["wrapper.Read"]
    end
    subgraph contract["契约仓库"]
        D["CatalogClient.Read"]
        E["demo.Catalog 的服务描述"]
    end
    subgraph server["服务端仓库"]
        F["RegisterCatalogServer"]
        G["Executor.Read"] --> H["persist"]
    end
    C --> D
    D -->|gRPC| G
    E -.-> D
    F -.-> G
```

在本仓库运行以下测试即可验证多根目录去重、服务匹配、流式方法、缺失注册和多个候选实现。测试会在临时目录创建独立的 Go 模块，无需启动 gRPC 服务。

```sh
go test -count=1 ./internal/analysis -run 'TestMultiRoots|TestTrace|TestHTTP|TestAPICollision' -v
```

### Nebula 与 Infra Utils 框架分析

LogicMap 会从 Go 源码识别 `ServiceContext` 和 `infra/utils` 的注册表。App 打开 API 调用链后，在入口函数详情展开「框架依赖」，可查看当前链路用到的逻辑实例、业务字段、方法、调用位置和注入位置。服务泳道的 gRPC 节点显示注册名，下游节点列出已识别的 Redis 和数据库访问。分析过程不连接业务数据库或 Redis。

- 支持结构体初始化、后续赋值、常量索引、带存在检查的取值、单层或多层包装函数，以及可追溯的客户端和模型构造。多个可能的注入来源标为候选，动态索引无法确定时保留原调用关系。
- 从 `GetGRPCMap`、`GetDBMap`、`GetRedisMap` 等注册表提取逻辑名，也识别 Tair、Elasticsearch、Kafka 和 RocketMQ 的客户端注入。注册名不能证明线上地址或实际执行结果。
- 对明确绑定到 gRPC 注册表的客户端，即使请求类型与方法名不同，也会根据字段类型和 go.mod 提示缺失依赖。下载对应版本后可继续追踪实现。
- 数据库访问沿调用路径标注实例，支持从模型构造、辅助函数返回的 SQL 和 `JoinQueryList` 参数提取表名。条件选表与关联查询分开展示。动态列、分支和条件以源码依据为准。Redis 的 `Eval` 和 `EvalSha` 标为脚本执行，无法静态确定时保留动态键，不推断脚本的实际读写。
- 识别 `threading.AsyncRunWithWg`、`AsyncRunWithEg`、`AsyncRunSafe` 和 `NewPool` 创建的任务池。仅将能匹配同一等待对象的内联任务汇合。Redis 批量封装支持 `MGetReturnMap`、`HMGetReturnMap` 和 `MSetEXLimit1000`，后者显示秒级过期参数。

```sh
logicmap api trace POST /reports -depth 32 -db ./workspace
logicmap api trace POST /reports -depth 32 -json ./workspace | jq '.Framework'
```

CLI 的 `-flow-html` 也包含框架依赖。跨服务部署核对仍可通过 CLI 的 `-live` 使用。

### 动态分表与查询条件

在服务泳道选中下游处理节点，展开数据库访问。能从源码追溯到分组函数、配置解码和模型构造时，详情里会显示「分表定位」。输入进入数据库分支的数字串，可选择仅按源码分组、读取本地映射，或用本机 `default` 配置只读查询 Apollo。默认离线，输入不会传给 Apollo。

```sh
logicmap api trace POST /orders -db ./workspace
logicmap api trace POST /orders -db -shard-values 20143,20211,20125 -shard-config ./mapping.json ./workspace
logicmap api trace POST /orders -db -shard-values 20143,20211 -shard-profile default ./workspace
```

`logicmap trace` 也支持这三个参数。单次最多 100 个值，每个最多 19 位。只提供 `-shard-values` 会显示分组和条件。结合源码推断的十进制前缀、加减偏移、配置键前缀和 JSON 字段，可以将每组值对应到物理表。仅支持能追溯到单个 IN 条件的这类模型查询。

例如，某服务取订单号前三位减 200，将结果与配置中的 `zone` 匹配，再读取 `relation`。本地映射文件可以这样写，模块名和命名空间需与下游源码一致。每次使用同一环境的映射。

```json
{
  "module": "example.org/orders",
  "namespace": "eu",
  "configurations": {
    "routing.a": "{\"zone\":1,\"relation\":\"orders_1\"}",
    "routing.b": "{\"zone\":2,\"relation\":\"orders_2\"}"
  }
}
```

多个来源可用 `{"sources":[...]}` 包装。命令适配器方式复用本机私有配置的 `discovery.appKeys` 和 `shards` 只读命令，支持 `{{app}}`、`{{namespace}}`、`{{prefix}}`。命令的 `rows` 指向由 `key`、`value` 组成的数组。缺失、冲突、脱敏或非法表名会保留未确认状态。结果代表给定输入下的查询分支，不验证线上缓存命中或 SQL 执行。

#### 仅看本地 Apollo 配置

在 App「分表定位」选择「仅看本地 Apollo 配置」，可输入环境名或留空查看各环境。CLI 使用 `logicmap api trace POST /orders -db -shard-profile config:prd ./workspace`，也可将 `config:prd` 改成 `config:` 列出各环境。函数追踪同样支持该参数。

此模式只显示下游模块的本地文件、应用 ID、服务地址和目标命名空间的订阅情况。无需输入分表值，不连接 Apollo，不读取发布值，不下载依赖。服务地址仅显示协议、主机和端口，动态表名保留未确认状态。

#### 在业务流程图中查看配置和选表过程

App 的数据库节点和服务总览会直接显示消费方应用、配置文件、命名空间、配置键前缀、读取字段与行号、分组规则、选表字段及查询条件。默认根据启动文件定位订阅。选「仅看本地 Apollo 配置」并指定环境后，点击「查看配置」即可更新图中的来源。环境留空时详情列出各环境，图中优先标注源码默认文件。无法确定唯一订阅时会标明原因。

```sh
logicmap api trace POST /orders -flow -shard-profile config:stage ./workspace
logicmap api trace POST /orders -flow-services -flow-html -shard-profile config:stage ./workspace > orders.html
```

CLI 的 Mermaid、离线 HTML 和 JSON 使用相同的查询摘要（`Database.FlowLines`）。例如源码遍历 `routing.` 前缀并按区域字段选表时，图中显示 `routing.*`。星号表示匹配范围，无法仅凭订阅文件确认完整键名、物理表或实际执行的 SQL。点击节点可核对配置读取、转换函数与调用路径。

#### 从工作区自动发现 Apollo

在可信工作区打开 App 的「分表定位」，选择「自动发现 Apollo · 只读」，点击「解析分表」。环境和分表值都可留空。CLI 的 `api trace` 和 `trace` 共用同一套解析，不需要创建本机 profile、导入快照或连接 Kubernetes。

```sh
logicmap api trace POST /orders -db -shard-profile auto ./workspace
logicmap api trace POST /orders -db -shard-profile auto:stage -shard-values 20143,20211 ./workspace
```

- 先沿调用链找到使用动态表的模块与版本，追踪实际读取的命名空间。对于 Infra Utils，可从 `conf.MustLoad` 的字符串参数或 `flag.String` 默认值定位启动文件，使用同一文件的 `Name`、`Apollo.Ip`、`Apollo.Cluster` 和 `Apollo.Namespace`。常规配置也支持 `app.id`、`apollo.meta`、`apollo.cluster` 等字段。没有启动路径时只接受唯一匹配的文件。
- 环境留空时按源码默认值选择。指定 `auto:stage` 时只考虑对应环境文件，例如 `etc/app_stage.yaml`。多份候选、订阅不符、集群内部地址或无匹配项时停止，不会切换到其他环境重试。灰度参数、部署启动参数和进程内缓存可能改变实际结果。
- 仅在明确选择自动发现后发送 GET。地址必须为 HTTP(S) 根地址。若同文件配置了 `Apollo.Secret`，使用它在本机签名。自动模式不读取其他配置的凭据，不执行外部命令，不跟随重定向，也不使用系统代理。HTTP 地址会明文传输签名请求及响应，请只在可信网络中使用，优先配置 HTTPS。
- 未输入分表值时显示配置来源和匹配数。输入后按源码计算分组和回源条件。对源码中明确检查映射并跳过缺失项的分组循环，只有成功取得发布数据时才标记跳过。读取失败时保留未确认状态。输出不包含原始配置或签名密钥。

#### 直连 Apollo Config Service

在 App「分表定位」选择「直连 Apollo Config Service」，输入本机配置名（默认 `apollo`）。CLI 的 `api trace` 和 `trace` 使用同一份配置。直连模式无需导入快照，也无需 Kubernetes、工作负载发现或 `-live`。

在用户配置目录的 `com.chowyu12.logicmap/live/apollo.json` 保存以下独立配置，macOS 用户配置目录为 `~/Library/Application Support`。文件仅允许本人写入，建议权限 `0600`。替换为已获授权的地址、消费方应用和命名空间。

```json
{
  "environment": "test",
  "shardCluster": "default",
  "configService": {
    "url": "https://config.example.org",
    "apps": {
      "orders.api": {
        "namespaces": ["routing"]
      }
    }
  }
}
```

```sh
logicmap api trace POST /orders -db -shard-profile direct:apollo -shard-values 20143,20211 ./workspace
```

- `direct:` 要求配置中存在 `configService`，不会执行命令适配器。省略分表值时仅核对来源和匹配数量。未传配置名时仍默认离线。
- `environment` 用于匹配源码旁的应用配置，实际环境由服务地址决定。默认依次检查 `Apollo.AppID`、`apollo.app.id`、`app.id`、`Name`，可通过 `configService.appKeys` 覆盖。只请求授权列表内的消费方和命名空间。
- 按应用可选填 `ip`、`label` 匹配灰度范围，以及 `secretEnv` 指定签名密钥所在的进程环境变量名。签名请求要求 HTTPS 或回环地址。请勿将密钥写入仓库。使用隔离测试服务时可添加 `configService.simulation: true` 标记模拟结果。
- 通过 `GET /configs/{appId}/{cluster}/{namespace}` 请求完整发布，校验应用、集群、命名空间和发布标识。相同查询范围在一次分析中复用。禁止跟随重定向，超时 5 秒，响应上限 2 MiB。分组输入留在本机，配置原文和发布标识不进入报告。
- 返回的是该请求范围当前可获取的映射。灰度参数不同、实例未刷新或业务缓存命中都会影响实际执行。查询失败、返回范围不匹配或无匹配分组时，不会用本地候选补成已确认表名。

#### 核对 Apollo 配置来源

在「分表定位」选择只读 Apollo，留空分表值就能检查来源。CLI 使用 `logicmap api trace POST /orders -db -shard-profile default ./workspace`。JSON 输出的 `Database.ShardDiagnostics` 会列出本地应用标识来源、集群、命名空间属性、匹配数量和本地映射情况。未指定配置时仍默认离线。

对使用 Infra Utils 的服务，分表规则还会列出能从源码定位的启动入口、命名空间读取、映射转换和变更监听。若监听器重建映射前未直接重读配置，会提示可能沿用启动值。命名空间元数据可提供 `owner_app_id` 表示归属应用。其他应用的同前缀键只用于提示可能的公共来源，不会用于选表。

App 可选「Apollo + 本地客户端快照」，CLI 可同时传入两种来源。

```sh
logicmap api trace POST /orders -db -shard-profile default -shard-config ./client.json -shard-values 20143,20211 ./workspace
```

导入 agollo JSON 备份时，`appId`、`cluster` 和 `namespaceName` 必须与消费方匹配，映射来自 `configurations`。环境不符时忽略该文件。显式导入的无环境备份会标注环境未核实。快照仅在本地解析，推导的表名标为候选，不能证明运行中的实例已经加载该版本。

可在已有私有 profile 中为 `shards` 补充以下可选字段。数据源命令仅来自用户私有配置。示例中的程序路径需替换为已授权的只读适配器。

```json
{
  "shardCluster": "default",
  "publicValuesHidden": true,
  "shardNamespaces": {
    "command": ["/opt/bin/list-namespaces", "{{app}}", "{{env}}", "{{cluster}}"],
    "rows": "data.list"
  },
  "shardUsage": {
    "command": ["/opt/bin/lookup-keys", "{{env}}", "{{prefix}}"],
    "rows": "data.list"
  }
}
```

- `shardNamespaces` 返回含 `name`、`is_public` 的记录。仅在适配器明确隐藏公共配置值时启用 `publicValuesHidden`，此时公共配置值不参与选表。
- `shardUsage` 按键前缀查询来源。只统计 `env`、`cluster`、`namespace` 和前缀一致的 `app_id` 与去重 `key`，忽略返回值。其他应用有同名键只能说明可能的来源，无法证明业务应用实际继承的配置。
- 模块内配置文件的 `app_id` 或 `appId`、环境、集群、命名空间都一致时，分表映射可作为本地候选。有冲突时不会自动选表。分组输入留在本机。

### 在自己的项目中追踪

在桌面端打开网关和下游服务所在目录，搜索 HTTP 方法和路径，在 API 详情中点击「追踪调用链」。也可以从「函数」选择入口。中间面板提供四个视图。

| 视图 | 适用场景 | 操作 |
| --- | --- | --- |
| **业务流程**（默认） | 从 HTTP 入口跟进下游实现和返回结果 | 定位流程阶段，点击节点后沿右侧分支继续 |
| **实现逻辑** | 看条件、处理步骤和返回值 | 点击规则行，在右侧核对对应源码 |
| **调用树** | 查看同一入口下的分支和跨仓库调用 | 用箭头折叠分支，选中函数后点击「查看实现逻辑」 |
| **选中路径** | 沿一条路径从入口走到目标 | 从左侧选择 gRPC 或普通调用，在右侧核对生成客户端、服务描述和注册位置 |

调用树优先排列同仓库的调用，行号指向调用位置。树的排列顺序不能用于推断运行顺序。递归和共享函数只展开一次，其他调用点标为「引用」。例如两处调用同一个校验函数时，两行都会保留。标为「候选」的实现需要结合实际注入或注册配置核实。

假设网关、生成代码和服务端分别位于三个目录。先用 `workspace` 确认扫描范围，再用相同的目录集合追踪入口。请将下面的目录和函数名替换为项目中的实际值。

```sh
./bin/logicmap workspace ./gateway ./contracts ./services
./bin/logicmap trace -func SubmitOrder -rpc '*' ./gateway ./contracts ./services
./bin/logicmap trace -func SubmitOrder -rpc Inventory.Reserve ./gateway ./contracts ./services
./bin/logicmap trace -func SubmitOrder -file api/orders.go -line 24 -json ./gateway ./contracts ./services > calls.json
```

- 入口重名时，使用 `-file`（相对所选根的路径）、`-root`（按 `workspace` 的顺序从 0 编号）和 `-line`（声明行）缩小范围。可使用带接收者的方法名。
- 默认输出节点、边与未解析项。文本选项 `-rpc` 按区分大小写的服务或方法名片段筛选，展示到每条匹配 RPC 注册边的路径。多个前缀时只显示其中一条最短前缀，可用完整图核对其他候选。
- `-json` 输出完整图，入口为 `Nodes[0]`。边的 `Line` 是调用点，目标节点的 `Line` 是声明位置。gRPC 边包含 `RPC`、`Descriptor`、`Registration`，能定位生成客户端时还有 `Client`。路径和符号名可能敏感。
- API 追踪和 App 默认深度 32，CLI 函数追踪默认深度 16，`-depth` 范围 1–64。最多展开 500 个函数，递归和重复调用共用节点。达到边界时检查 `Truncated`。每次追踪重新读取所选目录，入口发生变化后请先刷新索引。

### 业务流程图

在 API 详情里点「追踪调用链」，默认按业务阶段显示，每张卡片用一句中文概括工作内容。点击阶段可在原图展开其中的处理步骤、条件和循环，其他阶段保持收起。用工具栏的「收起阶段」回到概览，或切换「核心步骤」「完整流程」。参数校验、日志和常规错误处理折叠在相关步骤下。仅记录日志、转换或包装错误并返回的分支不会单列为业务阶段。切换到「核心步骤」可展开查看细节，也可直接在「完整流程」中核对。重试、降级、返回业务结果及数据访问仍保留在主图中。从入口沿箭头阅读，遇到判断时可以分别走「是」「否」两条路径。例如，库存不足会保留为业务结果，校验失败时写入的错误响应可展开查看。已解析的 gRPC 调用会在调用位置展开服务端处理，服务端返回后接回调用方的后续步骤。

CLI 和 App 共用同一套判断规则。分析器从当前代码块中查找给错误变量赋值的调用，结合分支中的返回值、字段赋值和中文日志概括处理方式。例如，循环中保存成功后退出会显示“判断保存订单是否成功，成功则停止重试”。读取缓存成功后仍需检查内容时，只提示检查能否复用缓存。失败只记日志、成功只补字段且两路立即汇合时，核心图合并为“查询成功后填充字段”。这些描述是静态推断，不能证明实际命中缓存或发生过重试。

点击带「＋」的节点可在右侧展开细节。再点具体步骤，完整图会定位到该步骤。核心图省略了部分分支，核实异常路径时请使用完整图。

拖动画布可以平移，用「全图」查看分支分布，再用阶段菜单跳到目标步骤。选中节点后，右侧显示可继续的路径、所属函数和源码位置。需要查看辅助函数时可切换到「调用树」。

```sh
./bin/logicmap api trace POST /orders -flow . > orders.mmd
./bin/logicmap api trace POST /orders -flow-core . > orders-core.mmd
./bin/logicmap api trace POST /orders -flow-full . > orders-full.mmd
./bin/logicmap api trace POST /orders -flow-html . > orders.html
./bin/logicmap api trace POST /orders -flow -json . > flow.json
./bin/logicmap trace -func CreateOrder -flow .
```

例如，分页查询接口可能依次接收筛选参数、调用下游服务、查询当前页、转换记录并返回总记录数和明细。阶段根据控制流、函数调用、接口描述和字段注释归纳。连续操作和单入口、单出口的循环可归为同一阶段。出现提前返回、候选实现或跨服务分支时，会保留相应的路径。摘要是静态推断，接口注释也可能过期。

| 选项 | 输出 |
| --- | --- |
| `-flow` | 业务阶段 Mermaid 图 |
| `-flow-core` | 展开阶段的核心步骤 Mermaid 图 |
| `-flow-full` | 包含日志、校验和异常的完整 Mermaid 图 |
| `-flow-html` | 离线 HTML，点击阶段展开判断和处理步骤，可继续展开技术细节 |

四种模式都支持 API 和函数入口。`-flow -json` 的 `Flow` 为阶段图，每个阶段的 `Steps` 引用 `CoreFlow.Nodes` 中的步骤 ID。读取旧版核心图可用 `-flow-core -json`。核心节点的 `SourceID` 对应完整图中的步骤编号，`Details` 列出折叠的步骤。要读取全部连线，使用 `-flow-full -json`。若需一次获取三张图，可使用 `-logic -json`，其中 `Flow` 为完整图，`CoreFlow` 为核心图，`StageFlow` 为阶段图。

指定 `-repo` 后只扫描目标仓库的路由，跨仓库函数和 gRPC 服务注册仍会按需解析。App 在内存中最多保留 8 次追踪结果，切换工作区或刷新索引时清空。**修改源码后，请刷新工作区索引再追踪。** CLI 每次运行都会重新读取文件。

可以在命令末尾指定多个目录。`-flow` 与 `-rpc` 不能同时使用。加上 `-json` 后，`Flow.Entry` 是入口编号，`Flow.Nodes` 的 ID 从 1 开始，`Flow.Edges` 用 From、To 和 Label 表示流向与条件。每一步的 Function 是外层 Nodes 数组从 0 开始的下标，`Line` 和 `EndLine` 对应源码起止行。展开阶段可以核对每一步所属的函数及行号。

流程图根据 Go 语法、命名和注释静态整理，优先展开通往 gRPC 的路径与主要业务判断，部分辅助调用会收起。遇到无法确定的业务词会保留原名。候选实现需要核实，图中可能包含运行时不会走到的分支。业务流程支持按类型分支、通道收发和 `select`。同一等待组内能匹配到 `defer wg.Done()` 的匿名任务会在 `wg.Wait()` 汇合，条件启动的任务保留判断。独立后台任务单列结束点，箭头不表示真实调度顺序。

函数体顶层的 `defer` 在退出路径上按登记的逆序展开。遇到以 `return fn(...)` 结尾的直接回调封装时，流程会把传入的匿名函数放在实际执行点。例如，开启事务成功后执行回调，退出时再按结果提交或回滚。

当 HTTP 请求使用基址字段拼接固定路径时，图中单独标明已解析路径和待确认的主机。若封装函数按请求方法分支，只有在调用处能确定请求方法时才排除不匹配的分支。

业务流程展开预算约为 6,000 个节点。递归、复杂跳转、条件或循环内登记的延迟调用、调用图或流程图达到上限时，`Flow.Partial` 会提示流程不完整，`Flow.Reasons` 列出原因。CLI 导出和 App 共用这些提示。即使没有截断，动态调用也可能遗漏。导出内容可能包含源码字面量，分享前请检查。

### 服务总览

App 在识别出多下游服务或存在跨服务并发任务时默认打开「服务总览」。单个下游也可手动切换。沿紫色实线进入下游，沿绿色虚线回到调用方的下一步。串行调用依次衔接，独立的并发任务从同一个节点分出，在匹配的等待点汇合。判断分支和候选实现不代表并发。点击节点查看证据，切换回「业务阶段」可继续查看数据库、Redis 和业务细节。

```sh
./bin/logicmap api trace GET /reports -flow-services ./gateway ./service
./bin/logicmap api trace GET /reports -flow-services -flow-html ./gateway ./service > services.html
./bin/logicmap trace -func Reports -flow-services -json ./gateway ./service
```

`-flow-services` 默认导出 Mermaid，加 `-json` 时读取 `Flow`，普通 `-logic -json` 的总览位于 `ServiceFlow`。总览独立于阶段图的展开上限，展示静态解析到的 gRPC 路径以及有类型证据的客户端调用。支持同一变量的 Go/Wait、goroutine 内 defer Done 配合 Wait，以及按列表启动任务的常见写法。没有匹配等待点时标为异步。任务数按源码启动位置计算，条件任务可能不执行。通道同步、动态调度、无法解析的封装和运行时调用顺序仍需核实。

点击「并发」节点可按启动行号逐项定位。任务清单保留同一方法的多次调用和条件启动分支。CLI 的 Mermaid 和离线 HTML 也列出任务，JSON 的 `Flow.Edges[].Task` 对应任务说明。

- 「实现」表示已追到服务注册和处理方法，接口绑定仍可能是静态候选。
- 「版本候选」表示缺少下游指定版本，路径参考了入口模块明确导入的较新版本。节点的 `VersionNote` 给出两版依据。
- 「仅客户端」表示依赖类型和请求类型来自同一包，且请求类型与调用方法匹配，但服务端源码不足。节点的 `Boundary` 提供模块版本、接收者和方法名。该调用保留在调用方泳道，不计为已确认的 gRPC 连线。
- 「未识别跨服务调用」包括本地任务和证据不足的任务，不能据此断定没有远程访问。

### 数据库查询

App 的阶段图借鉴 Archify 工作流的泳道、分支连线和选中路径高亮。按服务划分泳道，入口处理和最终 HTTP 响应归属入口服务，gRPC 客户端封装和普通工具函数跟随调用方。进入下游实现时切换到目标服务，紫色实线表示调用，绿色虚线表示返回。顶部「依赖定位」直接显示调用方 → 被调用方和方法名，可跳到具体阶段。点击节点查看路径或展开阶段，切换到完整流程可检查日志、异常和回调。识别到的回调标为候选，实际是否执行取决于调用方。

在「业务流程」中点击绿色的「数据库查询」卡片，右侧显示查询表、统计方式、排序和分页。展开「筛选条件」「数据库读取列」「接口返回字段」可对照字段含义。调用路径和源码依据保留入口、gRPC、模型和 SQL 构造或执行位置。接口字段按契约展示，可能经过重命名或转换，并不保证与读取列一一对应。

```sh
./bin/logicmap api trace GET /reports -db ./gateway ./service
./bin/logicmap api trace GET /reports -db -json ./gateway ./service > queries.json
./bin/logicmap api trace GET /reports -flow-html ./gateway ./service > report.html
./bin/logicmap trace -func Reports -db ./service
```

将示例路径和入口替换为项目实际值。`-db` 输出数据库读写和外部资源报告。配合 `-json` 返回节点数组，`Database` 包含表、操作和字段信息，`Resource` 包含 Redis、对象存储或 HTTP 等资源的操作、位置和路径。可静态解析的 Redis 键及过期参数也会列出。流程 JSON 使用相同字段。JSON 节点的 `ServiceLane` 标识当前服务，`Callee` 与 `RPC` 标识目标服务和 RPC 方法。连线的 `Transfer` 为 `call` 或 `return`，分支条件保留在 `Label`。CLI Mermaid 按服务生成子图，离线 HTML 与 App 共用服务泳道。服务显示名优先取实现所在 Go 模块的短名，无法区分同一模块内的调用时使用 gRPC 服务名。资源按钮显示最近的 gRPC 服务或入口仓库、可识别的 SDK 或客户端和操作名，例如 `gateway → 阿里云 OSS GetObject`。仓库和客户端名称不能确定部署实例。Mermaid 提供摘要，离线 HTML 与 App 共用泳道布局，点击节点可跳转到阶段、字段和来源。即使关闭 JavaScript，也能通过下方的阶段链接逐步查看。

分析器可识别部分直接传给数据库客户端的 SELECT、JOIN、INSERT、UPDATE、DELETE、批量写入，以及通过构造函数设置表名、用格式化语句生成 SQL 的模型查询。它根据实际调用参数、比较运算符、分页表达式、结构体标签和接口注释生成说明。多候选、运行时拼接、动态表名、复杂 ORM 或跨层字段变换可能无法完整识别。报告只表示源码可推断的路径，未识别到查询也不能据此排除数据库访问。分析不会连接数据库或执行项目代码，导出的报告可能含内部表名、字段及 SQL 字面量。

### 从实现中读出业务规则

切换到「实现逻辑」可逐个函数查看细节。连续的提前返回条件会整理成按顺序匹配的判定表，其他步骤按缩进展示分支、循环、计算和返回值。点击行号可核对源码。要查看指定函数，可在调用树选中节点，再点击「查看实现逻辑」。

```sh
./bin/logicmap api trace POST /orders -logic .
./bin/logicmap trace -func CreateOrder -logic -json .
```

以 [CreateOrder](sample/order.go#L23-L37) 为例，第一条命令可以用来核对以下行为。

| 源码行 | 条件 | 结果 |
| --- | --- | --- |
| 24–25 | 用户校验失败 | 返回「用户无效」，跳过后续处理 |
| 27–30 | 用户校验通过 | 先计算总价，有优惠券时应用优惠 |
| 31–32 | 锁定库存失败 | 返回「库存不足」，跳过保存和发布事件 |
| 34–36 | 锁定库存成功 | 保存订单、发布事件，返回「订单创建成功」 |

这里的优惠券判断只影响折扣，两个分支都会继续尝试锁库存。对于连续命中即返回的判断，桌面端会按源码顺序列出判定表，最后一行给出其余情况的结果。

要在脚本里读取总览，可用 `jq` 将每个步骤关联到对应的函数和源码行。

```sh
./bin/logicmap api trace POST /orders -logic -json . |
  jq -r '.Overview[] as $i | .Nodes[$i].Name as $fn |
    .Logic[$i].Steps[]? | [$fn, .Line, .Depth, .Kind, .Text] | @tsv'
```

`-logic` 从 Go 语法树提取步骤和注释。JSON 中的 `Overview` 是选入总览的节点编号，`Logic` 按节点编号保存各函数的步骤。内容可包含源码表达式和字面量。总览按调用位置和方法名选取代表性实现，可能漏掉其他分支。复杂语句保留原表达式，候选路径、注释和静态推断都需要结合源码核实。

### 下游仓库没有检出时

`api trace`、`trace`、`api callers` 和桌面调用链优先使用工作区源码。若某个已导入的模块不在工作区，分析器会按调用方 `go.mod` 中的 `require` 版本查找本机已解压的 Go 模块缓存，仅补充带有 gRPC 服务描述的模块。查找顺序为环境变量 `GOMODCACHE`、首个 `GOPATH/pkg/mod`、默认的 `~/go/pkg/mod`。默认离线，下载依赖也不会编译或运行被分析项目。

- 调用树标记「Go 缓存」，节点详情显示模块名、版本和源码。缓存不会增加工作区 HTTP 入口。CLI 的 JSON 用 `Repositories[].Cached` 标记缓存来源，默认不附源码，使用 `-json -cache-source` 可附带缓存中命中的函数源码。
- 缓存版本只是静态分析依据，未必等于线上部署版本。分析器递归读取缓存模块自身的导入和 `go.mod`，优先匹配该模块声明的版本，跳过适用的 `replace`。追踪入口时，如果间接依赖的指定版本不可用，只有入口模块明确导入同一包的较新版本时，才使用该版本作为候选。不会从缓存中任取最新版本。可直接添加目标源码目录后重新追踪。若缓存仅有客户端和契约，仍需服务注册和实现源码才能继续向下追踪。

### 从外部 HTTP 追到接口实现和数据表

在 App 中选择包含调用方、HTTP 服务端和共享模型的父目录，或把这些仓库作为多个目录加入工作区。打开入口 API 的「服务总览」，沿 HTTP 调用箭头进入「HTTP 实现」，展开「实现依据」和数据库查询核对控制器、方法、表名和调用路径。两个业务分支即使使用同一路径，也分别保留调用与返回。

```sh
./bin/logicmap api trace POST /reports -flow-services -flow-html ./gateway ./downstream ./shared > report.html
./bin/logicmap api trace POST /reports -db ./gateway ./downstream ./shared
./bin/logicmap api trace POST /reports -logic -json ./gateway ./downstream ./shared |
  jq '.ServiceFlow.Nodes[]? | select(.HTTP) | {ServiceLane, HTTP, Accesses}'
```

- Go 按方法与静态路径匹配已注册接口，再追踪函数、gRPC 和数据库操作。PHP 支持由模块配置、控制器和动作组成的约定路由，沿类引用、继承、模型表名、关联表和部分 SQL 读取追踪。对于 PHP 封装中的配置默认路径，还可接续一层 Go 接口。
- 结果是源码候选。可识别的基址配置项会随节点展示。网关重写、运行时配置、动态 SQL 和动态分派可能改变结果。多个匹配不合并表，未命中时保留请求证据。分析不执行 PHP 或访问业务接口。
- CLI 的 `-db` 汇总访问，JSON 的 `HTTP.Steps` 提供实现位置，`Accesses[].Database.Path` 保留从入口到查询的路径。服务端源码需要加入工作区，下面的依赖下载只补 Go 模块。

### 实时追踪 Kubernetes、Apollo 和网关

App 默认在本地分析调用关系，可导入路由快照。CLI 可选用 `-live` 核对跨服务调用的部署版本和路由。

```sh
./bin/logicmap api trace POST /reports -live default -db ./gateway ./ledger
./bin/logicmap api trace POST /reports -live default -flow-services -flow-html ./gateway ./ledger > live.html
./bin/logicmap trace -func Reports -live default -json ./gateway ./ledger | jq '.Live'
```

macOS 配置路径为 `~/Library/Application Support/com.chowyu12.logicmap/live/default.json`。其他平台使用 Go 用户配置目录下的 `com.chowyu12.logicmap/live/<名称>.json`。配置可执行本机工具，须由本人维护，建议权限 600。工作区和导入的离线快照均不能定义命令。使用工具自身的凭据管理，避免把令牌放入参数。

下例使用 kubectl 和两个示意性的只读适配器。换成自己的工具路径、参数及 JSON 字段位置。命令按参数数组直接执行，不经过 shell，不展开环境变量。建议限定集群、命名空间、应用、环境和日志范围。

```json
{
  "environment": "prod",
  "hours": 24,
  "kubernetes": {
    "command": ["/usr/local/bin/kubectl", "--context", "prod", "-n", "shop", "get", "deployments", "-o", "json"],
    "rows": "items"
  },
  "services": [{
    "module": "example.org/billing",
    "workload": "billing",
    "image": "registry.example.org/shop/billing",
    "tagPattern": "^release-([a-f0-9]{7,40})$",
    "keys": ["ledger.base"],
    "apollo": {
      "command": ["/opt/bin/read-release", "prod", "billing", "application"],
      "rows": "releases"
    }
  }],
  "gateway": {
    "command": ["/opt/bin/query-access", "--from", "{{from}}", "--to", "{{to}}", "--hosts", "{{hosts}}", "--paths", "{{paths}}"],
    "rows": "results",
    "limit": 100
  }
}
```

- `rows` 是点分隔的数组路径，根数组可省略。Kubernetes 支持 Deployment 列表或包含 `name, images, replicas, updated_replicas, available_replicas` 的记录。镜像标签正则用一个捕获组提取提交或 Go 版本。通过本机 Go 获取对应源码并校验版本，沿用本机代理与私有模块设置。仅服务端注册切到部署版本，客户端保留 go.mod 版本。当前优先使用工作区内的同名本地模块，部署切换适用于缓存模块。
- Apollo 返回单条当前生效发布，支持 `{"release_id":42,"configurations":{"ledger.base":"https://ledger.example.org"}}` 或 configurations 下的 key/value 列表。仅使用指定的基址项。生产配置、原始日志和命令输出不写入快照。
- 网关收到本次调用链中已配置模块的静态路径与主机。占位符 `{{from}}`、`{{to}}` 是 Unix 秒，时间窗口 1–168 小时。`{{hosts}}` 和 `{{paths}}` 是带单引号的 SQL 列表，`{{hostTerms}}` 是 JSON 字符串内以 or 连接的双引号主机词组。返回按 host、method、path、service 聚合的记录，另含正整数 hits。service 对应仓库目录名。可用 limit 防止截断的结果被当作唯一目标。
- 每次实时追踪查询配置中列出的服务，只对匹配的基址和路径查询网关。命令失败、发布未完成或数据不完整时会提示错误，可以重试或切回源码分析。没有网关命中时保留配置或源码候选。JSON 的 Live 提供时间、版本、发布和路由计数。`-live` 与 `-http-config` 互斥。

#### 按调用链自动发现服务

使用一份环境配置即可替代逐个填写的 `services`。CLI 的 `-live default -db` 和服务总览 HTML 也展示映射。完整 JSON 使用 `Live.Mappings`，可按以下方式查看。

```sh
./bin/logicmap api trace POST /reports -live default -logic -json ./workspace |
  jq '{services:.Live.Mappings, routes:[.ServiceFlow.Nodes[]? | select(.HTTP) | .HTTP.Route]}'
```

下例保留环境级规则，工具名称均为示意。把 `default.json` 放到上述用户配置目录，换成已授权的只读数据源。也可以保留旧的手工模式，使用不同配置名进行对照。

```json
{
  "environment": "prod",
  "hours": 24,
  "kubernetes": {
    "command": ["/usr/local/bin/kubectl", "--context", "prod", "get", "deployments", "-A", "-l", "app in ({{modules}})", "-o", "json"],
    "rows": "items"
  },
  "discovery": {
    "modulePrefix": "example.org/",
    "workload": "prod-{{module}}",
    "tagPattern": "^release-([a-f0-9]{7,40})$",
    "appKeys": ["apollo.app.id", "app.id"],
    "fetchMissing": true,
    "apollo": {
      "command": ["/opt/bin/read-release", "prod", "{{app}}", "application"],
      "rows": "releases"
    }
  },
  "gateway": {
    "command": ["/opt/bin/query-access", "--from", "{{from}}", "--to", "{{to}}", "--hosts", "{{hosts}}", "--paths", "{{paths}}"],
    "rows": "results",
    "limit": 100
  }
}
```

1. 从入口和可达 gRPC 实现定位所属 Go 模块，限定在 `modulePrefix` 范围内。以除去主版本后缀的模块短名生成 `{{modules}}` 列表，按 `workload` 模板和镜像仓库末段精确匹配。跨命名空间同名、多个镜像、发布未完成等情况会标记待核实。正式与灰度版本需在工作负载模板或数据源选择器中区分。
2. 按镜像提交复用或下载部署源码，重新追踪新增下游。工作区内的服务继续分析本地代码，并单独注明集群版本。自动发现最多处理 64 个模块、3 轮部署版本。启用 `fetchMissing` 会通过本机 Go 额外获取范围内缺失的精确客户端版本，最多 3 轮、12 个版本。
3. 按 `appKeys` 优先级查找模块内环境配置，包括根目录、config、configs、etc、conf。每个键先查所选环境，再查通用文件，键名区分大小写。用唯一的应用标识替换 `{{app}}` 查询生效发布。只提取调用链中实际引用的 HTTP 基址键。
4. 将解析到的主机和静态路径交给网关聚合查询。没有发现适用的 HTTP 路径时跳过网关。聚合结果按主机、方法、路径和目标服务核对。命中说明这条路由存在，无法证明某次入口请求实际走过该分支。

#### 排查 HTTP 路径缺失

使用以下命令核对 HTTP 路由、配置键、调用文件与行号。

```sh
logicmap api trace POST /orders -live default -depth 32 -db .
logicmap api trace POST /orders -live default -depth 32 -json . | jq '.Live | {Paths, Routes, Requests, GatewayWarning}'
```

- 从实际发送点回溯最多 8 层封装，支持跨模块传参、字符串拼接、格式化、常量、单一函数选项赋值、配置中的完整 URL 和部分链式客户端。只创建请求而未发送时跳过。动态地址、相对路径缺少主机、未识别到发送点会分别说明。输出省略查询参数和片段。
- 仅向已配置的网关日志源查询有发布配置依据的主机及确定路径。源码中的固定地址单独显示。可在私有实时配置中增加与 `gateway` 同结构的 `gatewayFallback`，两者可用 `name` 标明来源，`hours` 指定 1–168 小时的窗口，省略则沿用顶层值。
- 主来源缺少相同主机、方法、路径的记录时才补查，已有命中不重复计数。补查失败保留主结果并显示警告。若上游标识仅回显请求主机，保留流量证据并跳过服务及数据库归属推断。日志聚合次数包含其他调用方的请求。

#### 从网关上游定位 Kubernetes 服务

网关日志只能回显原主机时，可以在网关聚合中增加 `address`（单个上游 IP 和端口）及可选的 `backend`（重写后路径，去掉查询参数），并按两者分组。私有实时配置增加以下数据源，沿用 `discovery.modulePrefix` 和 `tagPattern`。

```json
{
  "upstreams": {
    "command": ["/absolute/path/to/read-service", "{{ip}}", "{{port}}"],
    "rows": "items"
  }
}
```

只读程序按集群返回候选数组。每行包含 Service、关联工作负载及从发布元数据或构建记录取得的 Go 源码模块路径。以下为一条示例记录。

```json
{
  "cluster_ip": "10.0.0.8", "name": "catalog", "namespace": "shop",
  "ports": [{"port": 80, "protocol": "TCP"}], "selector": {"app":"catalog"},
  "module": "example.org/apps/store/catalog",
  "workload": {
    "namespace": "shop", "name": "catalog-v2", "labels": {"app":"catalog"},
    "replicas": 2, "updated_replicas": 2, "available_replicas": 2,
    "images": ["registry.example.org/shop/catalog:build-1234abc"]
  }
}
```

必须精确匹配 ClusterIP、TCP 端口、命名空间和全部选择器，且已完成发布。候选冲突、镜像不唯一或提交不匹配时停止关联源码。开启 `fetchMissing` 后可下载对应提交。只在目标模块内匹配 HTTP 方法及路径，复用外层已确定的直接 gRPC 依赖部署版本。没有转发路径时按原路径匹配，无法排除未记录的重写。

使用 CLI 的 `-db`、`-flow-html`、`-json` 查看。JSON 证据位于 `Live.Requests[].Implementation`。已识别的同配置映射开关会标出当前分支是否启用。SQL 为静态可达查询，动态分表保留选表表达式。网关总流量不能用于判断单个调用方的分支命中或 SQL 执行次数。

### 核对部署版本与 HTTP 网关路由

默认沿工作区和 go.mod 分析。调用方引用的客户端版本可能早于服务端部署。App 在调用链顶部点击「导入路由快照」，选择单环境 JSON 或 YAML。「取消部署快照」恢复默认。快照在当前工作区会话内生效，重新打开目录后需重新选择。

```sh
./bin/logicmap api trace POST /reports -http-config routes.yaml -flow-services -flow-html ./gateway ./ledger > report.html
./bin/logicmap api trace POST /reports -http-config routes.yaml -db ./gateway ./ledger
./bin/logicmap trace -func Reports -http-config routes.yaml -logic -json ./gateway ./ledger
```

```yaml
environment: prod
observedAt: "2026-01-02T00:00:00Z"
deployments:
  example.org/billing: v1.2.3
sources:
  - module: example.org/billing
    app_id: billing
    namespace: application
    release: 42
    configurations:
      ledger.base: https://ledger.example.org
routes:
  - {host: ledger.example.org, method: GET, path: /entries, service: ledger, hits: 16}
```

- 快照最大 2 MiB。只需提供相关配置项和路由聚合记录。工具不会登录配置中心、请求业务接口或执行快照中的命令。请勿将私有快照提交到公共仓库。
- 可选的 `deployments` 指定 Go 模块在本机模块缓存中的精确部署版本。对于从缓存加载的 gRPC 服务，保留原客户端，只切换同一服务、同一方法的注册实现。版本缺失或描述不匹配时报告缺口。工作区本地模块优先。JSON 的 `Edges[].Deployment` 展示版本差异。
- 从基址映射的字符串索引提取配置项。优先使用同模块的配置中心快照，再读取模块内的配置文件（如 `config/app-prod.yaml`、`.env.prod`）。按主机含端口、方法和路径精确匹配网关，`service` 填目标仓库目录名。多目标、配置冲突或只有其他主机匹配时不合并数据库访问。
- `HTTP.Route` 记录配置来源和网关依据。省略 `hits` 表示路由规则，正数表示采样窗口内该路由的观测次数。按路径聚合的次数不等于某个入口的请求量，不能据此证明单次请求执行了某个分支。处理函数和数据表仍由源码静态推断。

### 按调用链下载缺失依赖

在 App 调用链顶部点击「下载缺失依赖」。悬停可查看缺失的模块及版本。下载完成后，LogicMap 自动重新分析当前入口。点击「下游处理」查看该服务实现可达的 SQL、表名、查询条件、源码依据和外部 HTTP 路径。遇到没有后端源码的 HTTP 接口，追踪停在请求位置，不推断背后的表。

```sh
./bin/logicmap api trace GET /reports -fetch-deps -flow-services -flow-html ./gateway > services.html
./bin/logicmap api trace GET /reports -fetch-deps -db ./gateway
./bin/logicmap trace -func Reports -fetch-deps -logic -json ./gateway
```

- 仅对当前链路有类型证据的客户端和通向 RPC 的版本候选，按声明模块的 `go.mod` 选择精确版本。跳过本地替换和已缓存版本。每次最多三轮、十二个模块，重复调用共用缓存。失败保留已有证据，可修复网络或权限后重试。
- 需要已安装 Go。下载在临时目录调用 `go mod download -json 模块@版本`，不改项目的 `go.mod`、`go.sum` 和 `go.work`。模块路径和版本会发给本机 Go 配置的代理或代码托管服务。分析私有仓库前请确认 `GOPRIVATE`、`GONOPROXY`、`GONOSUMDB` 和 Git 凭据。桌面应用可能不继承终端的临时环境变量。
- 调用图 JSON 的 `MissingModules` 和 `Downloads` 分别记录仍缺失的版本和下载结果。服务总览下游节点的 `Accesses` 列出各自的数据库与 HTTP 证据，嵌套 RPC 的操作归属对应下游。即使完整流程达到节点上限，`-db` 仍会补充服务总览中识别的访问。静态可达不代表每次请求都执行。

**核对实际命中的缓存版本**。将路径和目录替换为自己的项目。下方命令仅列出调用图节点实际引用的缓存根目录，同一版本只输出一次。

```sh
./bin/logicmap api trace POST /v1/orders -json ./gateway |
  jq -r '[.Nodes[] as $n | select(.Repositories[$n.Repo].Cached) |
    .Roots[$n.Root]] | unique[]'
```

没有输出时，先检查目标是否已由工作区源码解析，再查看 `Gaps`。如果只想复现版本选择和缓存回退行为，可在 LogicMap 根目录运行 `go test -count=1 ./internal/analysis -run 'TestCachedRPC|TestCacheVersionPerCaller' -v`，测试使用临时缓存。

### 如何核对结果

| API 目录中的现象 | 排查方法 |
| --- | --- |
| 用实际请求地址找不到接口 | 先用 `api search` 搜索路径片段，再按列表中的方法和模板查询。例如注册路径为 `/orders/{id}` 时，使用 `api show GET '/orders/{id}'`。 |
| 同一请求匹配多个仓库 | 从 `api list` 取得 `#N`，将数字传给 `-repo`。保持工作区目录集合不变，以免遗漏下游服务。 |
| 接口标记为「待确认」 | 用 `api show` 检查注册位置和入口。只有契约定义时，补齐 Go 路由代码。遇到匿名处理函数时，可从「函数」选择已知的下游方法继续追踪。 |


| 看到的结果 | 下一步 |
| --- | --- |
| 工作区有导入关系，但没有 gRPC 连线 | 去掉 `-rpc` 查看未解析项。确认扫描范围包含 `go.mod`、生成的 Go 客户端、服务描述及注册代码。只有 `.proto` 文件时无法定位 Go 实现。 |
| 同一 RPC 出现多个注册位置 | 对照注册文件、入口和部署配置核实。开发环境与生产环境的注册点可能同时出现在图中。 |
| 路径停在接口或动态绑定处 | 查看 `Gaps` 中的调用行和原因。补齐缺失的实现仓库后刷新工作区，再次追踪。 |
| 调用图显示已截断 | 深度不足时增大 `-depth`。若已达到节点上限，改用靠近目标的下游方法作为入口。 |

`-rpc` 用于筛选文本路径，不能和 `-json` 同时使用。`calls.json` 供脚本处理，离线 HTML 当前不支持导入该格式。

### 匹配依据与边界

分析器根据 Go 导入、接收者、结构体字段、局部变量和构造函数的首个返回类型查找方法。支持跨包访问包级客户端变量。接口工厂返回的具体类型、显式接口检查（如 `var _ Reader = (*reader)(nil)`）和接口变量的结构体初始化提供候选实现。若结构体字段直接引用工作区外的 SDK 类型，调用树会标注可识别的外部调用点，不会继续推测 SDK 内部实现。标准 Go gRPC 生成代码通过 `grpc.ServiceDesc` 的服务全名、处理接口和方法列表识别，包含一元与流式方法。再根据 `Register…Server` 的实参类型查找服务实现，继续跟进其 Go 方法。分析过程只读取源码，不发起 RPC。

这是静态可达性分析。闭包中的调用也会被收录，分支条件和部署环境不会被执行或求值。多注册点、同名副本和接口推断需结合标记核实。缺少生成文件、动态注入、反射、嵌入方法、复杂赋值和跨包接口绑定可能产生漏判或误判。未解析的部分调用列入 `Gaps`，不保证覆盖全部外部调用。没有匹配的服务注册时不会按同名业务方法猜测目标。

## 命令行

```sh
# 省略路径时扫描当前目录
./bin/logicmap analyze

# 只查看指定函数，或用接收者区分同名方法
./bin/logicmap analyze -func CreateOrder sample
./bin/logicmap analyze -func '(*Service).Run' /path/to/project

# 生成可在浏览器中打开的报告
./bin/logicmap analyze -json sample > report.json
```

选项写在路径之前。默认输出文件、行号、函数名和节点数。加上 `-func` 后，文本输出还包含入口、节点和连线。**从入口编号开始沿连线阅读**，节点编号不代表执行顺序。示例中的 `#4 → #5 是` 表示节点 4 的条件为真时跳到节点 5。

### `analyze` 的 JSON 报告

**报告包含匹配文件的完整源码。** 即使使用 `-func`，同一文件中的其他代码也会出现在 `Source` 中。分享报告前请检查内容。

| 字段 | 含义 |
| --- | --- |
| `Version`、`Project` | 报告格式版本（当前为 1）和输入目录或文件名 |
| `Files[].Path`、`Package`、`Source` | 相对路径、包名和按行拆分的源码 |
| `Files[].Functions[]` | 函数名、起止行号、入口、节点和连线 |
| `Entry`、`Edges[].From`、`Edges[].To` | 当前函数 `Nodes` 数组中从 0 开始的下标 |
| `Nodes[].Kind`、`Text`、`Line`、`End` | 节点类型、显示文本、从 1 开始的起止行号 |
| `Edges[].Label` | 条件分支标为「是」或「否」，普通连线为空字符串 |
| `Warnings` | 跳过的语法错误文件及原因，无警告时为 `null` |

部分文件有语法错误时，CLI 继续分析其他文件。文本模式将警告写入标准错误，JSON 模式将警告放入报告。指定的根目录无法打开，或 `analyze` 找不到匹配函数时，命令以非零状态退出。

## 桌面应用

从源码构建需要 Go、Node.js（`^20.19.0 || >=22.12.0`）、npm、Rust、Cargo 和对应平台的 [Tauri 2 系统依赖](https://v2.tauri.app/start/prerequisites/)。以下命令在仓库根目录运行。

```sh
npm ci
npm run app
```

1. 启动后点击「选择一个或多个目录」。可选仓库共同的父目录，也可用「添加目录」合并其他位置。移除目录仅更新本次工作区，不删除文件。
2. 在「API 目录」搜索 HTTP 路径，或切换到「函数」搜索函数、包名或路径，也可在左侧限定仓库，在「模块」中选择具体模块。点击「仓库依赖」查看导入关系和候选来源。
3. 点击搜索结果后，桌面端才调用内置 CLI 读取对应文件的函数图。点击节点和源码行可双向定位，拖动画布平移，用左下角控件缩放。
4. 在工作区点击「反查 API」，选择「数据库表 / 字段」「gRPC 方法」或「Go 函数」。也可以从函数图或调用链直接反查。展开命中项可查看各步调用位置和服务注册信息。
5. 点击「返回工作区」保留搜索条件。切换分支或文件变化后可手动刷新索引。工作区保存在当前会话，重启后需要重新选目录。

### 构建 macOS 应用

```sh
npm run app:build -- --bundles app
open src-tauri/target/release/bundle/macos/LogicMap.app
```

构建脚本按本机架构编译 Go CLI，随应用一起打包。运行打包后的应用无需另装 Go。修改 Go 分析器后，重新启动 `npm run app` 或重新打包以更新内置 CLI。目前已在 Apple Silicon Mac 上验证，其他平台尚未验证。

## 浏览器预览

安装 Go、Node.js 和 npm 后，在仓库根目录运行 `npm ci`。已安装前端依赖时可跳过这一步。

- `npm run dev` 启动开发服务器，访问终端显示的地址。
- `npm run build` 生成单文件 `LogicMap.html`，可直接双击离线打开。
- 点击「导入 CLI 报告」，选择 `report.json` 查看函数图，或选择 `workspace.json` 浏览索引和依赖。浏览器版读取报告，直接扫描本地项目请使用 CLI 或桌面应用。

内置订单演示提供业务说明、接口目录、分支模拟和两份源码快照的对比。这些说明与接口信息由示例预设，导入真实项目后展示的是函数内静态分析结果。

## 分析范围与限制

- **控制流**：展开 `if`、`else if`、`else`、初始化语句和提前返回。重复调用分别创建节点。
- **函数图与实现逻辑** 在 `analyze` 函数图中，循环、`switch`、`select`、标签和跳转按单节点展示，后续连线只表示源码顺序。调用链的「实现逻辑」会另外展开 `for`、`range` 和普通 `switch` 中的步骤。函数内流程图与跨函数静态调用图分别展示。工具不推导运行时分派、并发调度或 `defer` 执行顺序。
- **扫描范围**：递归扫描目录时跳过隐藏目录、`vendor`、`node_modules`、`target`、符号链接和 `*_test.go`。可显式指定单个测试文件。当前不按构建标签筛选文件。
- **规模限制**：单个 Go 文件超过 32 MiB 时跳过并记录警告。多目录不共用总量上限，完整报告的内存占用随源码和节点数增长。单个函数超过 350 个节点时，界面保留源码并跳过图形布局。

## 开发与测试

| 位置 | 职责 |
| --- | --- |
| [api.go](api.go) / [路由识别](internal/analysis/api.go) / [接口定义](internal/analysis/api_dsl.go) | API 目录、契约合并、入口绑定与追踪 |
| [main.go](main.go) | CLI 参数、文本和 JSON 输出 |
| [internal/analysis](internal/analysis) | 目录扫描、Go AST 解析和函数内流程图生成 |
| [src-tauri](src-tauri) / [sidecar.js](sidecar.js) | 原生目录选择、内置 CLI 的构建和调用 |
| [workspace.js](workspace.js) | 多目录工作区、模块筛选、函数搜索和仓库依赖 |
| [trace.go](trace.go) / [trace.js](trace.js) | CLI 路径筛选、桌面端调用链与源码证据 |
| [trace.go 分析器](internal/analysis/trace.go) / [grpc.go](internal/analysis/grpc.go) | 解析 Go 调用目标、服务描述和注册实现 |
| [cache.go](internal/analysis/cache.go) / [缓存测试](internal/analysis/cache_test.go) | 按调用方版本查找本机 gRPC 模块 |
| [logic.go](internal/analysis/logic.go) / [规则测试](internal/analysis/logic_test.go) | 提取实现步骤、判定表和总览节点 |
| [project.js](project.js) | 报告读取、函数搜索、图形布局和源码联动 |
| [internal/demo](internal/demo) / [app.js](app.js) | 订单演示和示例快照对比 |

```sh
go test ./...   # 分析器与示例测试
go vet ./...    # Go 静态检查
npm test        # Go 测试、网页构建和离线 HTML 打包
node sidecar.js && cargo test --manifest-path src-tauri/Cargo.toml
```

桌面应用需另行运行 `npm run app:build` 验证打包。

## 许可证

[Apache License 2.0](LICENSE)
