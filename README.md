# LogicMap

LogicMap 把 Go 函数画成可交互的流程图。选中一个判断条件，就能看到两条分支分别通向哪里、哪些路径会提前返回，以及每个节点对应的源码行。

| 使用方式 | 适用场景 | 入口 |
| --- | --- | --- |
| CLI | 列出函数、检查分支、导出 JSON 报告 | [命令行](#命令行) |
| Tauri 2 桌面应用 | 直接打开本地 Go 项目，搜索函数并对照源码 | [桌面应用](#桌面应用) |
| 离线 HTML | 在浏览器中查看已有报告或体验订单演示 | [浏览器预览](#浏览器预览) |

三个入口使用同一种分析报告。分析在本机完成，无需模型密钥，不编译、运行或上传所选项目，也不下载所选项目的依赖。

## 快速开始

仅使用 CLI 需要 Go 1.27.4 或更高版本。以下命令以 macOS / Linux 为例。

```sh
git clone https://github.com/chowyu12/logicmap.git
cd logicmap
go build -trimpath -o bin/logicmap .
./bin/logicmap analyze sample
```

示例目录包含四个函数。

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

上图节选自示例逻辑。要查看完整流程，可在桌面应用中打开 `sample/`，或把下方生成的报告导入浏览器。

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

### JSON 报告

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

部分文件有语法错误时，CLI 继续分析其他文件。文本模式将警告写入标准错误，JSON 模式将警告放入报告。找不到匹配函数、读取失败或超过扫描上限时，命令以非零状态退出。

## 桌面应用

从源码构建需要 Go、Node.js（`^20.19.0 || >=22.12.0`）、npm、Rust、Cargo 和对应平台的 [Tauri 2 系统依赖](https://v2.tauri.app/start/prerequisites/)。以下命令在仓库根目录运行。

```sh
npm ci
npm run app
```

1. 点击左侧「打开 Go 项目」，选择包含 `.go` 文件的目录。
2. 按函数名或文件路径搜索，选中函数后查看流程图。
3. 点击节点查看源码和后续分支。点击右侧带节点的源码行可反向定位。
4. 拖动画布平移，使用左下角控件缩放或适应画布。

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
- 点击「导入 CLI 报告」，选择 `report.json`。浏览器版读取报告，直接扫描本地项目请使用 CLI 或桌面应用。

内置订单演示提供业务说明、接口目录、分支模拟和两份源码快照的对比。这些说明与接口信息由示例预设，导入真实项目后展示的是函数内静态分析结果。

## 分析范围与限制

- **控制流**：展开 `if`、`else if`、`else`、初始化语句和提前返回。重复调用分别创建节点。
- **折叠语句**：循环、`switch`、`select`、标签和跳转按单节点展示，后续连线只表示源码顺序。工具暂不推导跨函数调用链、运行时分派、并发调度或 `defer` 执行顺序。
- **扫描范围**：递归扫描目录时跳过隐藏目录、`vendor`、`node_modules`、`target`、符号链接和 `*_test.go`。可显式指定单个测试文件。当前不按构建标签筛选文件。
- **规模限制**：一次扫描的 Go 源码总量上限为 32 MiB。单个函数超过 350 个节点时，界面保留源码并跳过图形布局。

## 开发与测试

| 位置 | 职责 |
| --- | --- |
| [main.go](main.go) | CLI 参数、文本和 JSON 输出 |
| [internal/analysis](internal/analysis) | 目录扫描、Go AST 解析和函数内流程图生成 |
| [src-tauri](src-tauri) / [sidecar.js](sidecar.js) | 原生目录选择、内置 CLI 的构建和调用 |
| [project.js](project.js) | 报告读取、函数搜索、图形布局和源码联动 |
| [internal/demo](internal/demo) / [app.js](app.js) | 订单演示和示例快照对比 |

```sh
go test ./...   # 分析器与示例测试
go vet ./...    # Go 静态检查
npm test        # Go 测试、网页构建和离线 HTML 打包
```

桌面应用需另行运行 `npm run app:build` 验证打包。

## 许可证

[Apache License 2.0](LICENSE)
