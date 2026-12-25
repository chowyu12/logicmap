# LogicMap

在本地查看 Go 函数的判断、调用、返回和对应源码。Go CLI 生成静态分析报告，Tauri 2 桌面端通过随包分发的同一个 CLI 分析目录。分析过程不编译、运行或上传所选项目，也不需要下载其依赖。

## 命令行

仅需 Go。在仓库根目录运行以下命令。

```sh
go build -trimpath -o bin/logicmap .
./bin/logicmap analyze sample
./bin/logicmap analyze -func CreateOrder sample/order.go
./bin/logicmap analyze -json sample > report.json
```

默认列出函数及行号。指定 `-func` 后会显示入口编号、节点列表和连线，支持方法名或带接收者的名称，如 `'(*Service).Run'`。参数放在路径之前，省略路径会分析当前目录。JSON 的 Version 为 1，Files 中每个函数的 Entry、Edges.From 和 Edges.To 都是该函数 Nodes 数组的下标。

**报告包含匹配文件的完整源码**，即使指定了单个函数。分享前请检查内容。语法错误记入 Warnings，全部失败时退出码非零。

## Tauri 2 桌面应用

开发需要 Go、Node.js、Rust、Cargo 和当前平台的 Tauri 2 构建依赖。使用本机架构构建，应用内已打包 CLI，使用时不需要安装开发环境。

```sh
npm ci
npm run app
# 单独构建 macOS .app
npm run app:build -- --bundles app
```

构建产物位于 `src-tauri/target/release/bundle/macos/LogicMap.app`。点击左侧「打开 Go 项目」，选择含 Go 文件的目录。可按函数或文件名搜索，点击图中节点查看分支与源码，也可从右侧代码行定位节点。拖动画布平移，用左下角按钮缩放。修改 Go CLI 后，重新启动开发命令以更新内置程序。

## 浏览器与示例

`npm run dev` 启动网页预览。`npm test` 运行 Go 测试并构建可离线打开的 LogicMap.html。在浏览器里使用「导入 CLI 报告」打开 JSON。订单演示单独由 internal/demo 生成，业务说明、接口目录、分支模拟和两份快照对比仅用于演示。

## 分析范围

- internal/analysis 用 Go AST 构建函数内语句图，展开 if、else、初始化语句和提前返回。重复调用拥有独立的节点编号。
- 循环、switch、select、带标签语句和跳转按单节点展示，后续连线仅表示源码顺序。未推导跨函数调用链、运行时分派、并发调度或 defer 执行顺序。
- 目录扫描跳过隐藏目录、vendor、node_modules、target、符号链接和测试文件，不筛选构建标签。可显式传入单个测试文件。扫描的 Go 源码总量上限为 32 MiB，超过 350 个节点的函数仅展示源码。
