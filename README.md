<p align="center">
  <img src="picture/logo.png" width="184" alt="MPM Logo">
</p>

# MPM · 模型权重包管理器

Windows / Linux 下的独立 Go 命令行工具。把模型的**内容版本**和**网盘位置**分开：Git 保存相对路径、大小、SHA-256，权重留在本地或网盘。可盘点重复文件、锁定版本、断点传输、从指定提交恢复并验证。只发布存储部分，不含训练调度、Agent、账号、模型或外部程序加载器。

[![CI](https://github.com/waslesy/mpm/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/waslesy/mpm/actions/workflows/ci.yml) · [下载最新版本](https://github.com/waslesy/mpm/releases/latest)

Windows x64 下载 `windows-amd64.zip`，Linux x64 下载 `linux-amd64.tar.gz`。用 `Get-FileHash` 或 `sha256sum` 与 `SHA256SUMS.txt` 对照。解压后直接运行 `./kiln.exe mpm --help` 或 `./kiln mpm --help`，无需安装 Go。

## 源码结构

```text
main.go          CLI 入口，装配内置插件
core/            模型清单、版本、传输、凭据与插件接口
plugin/google/   Drive API、OAuth、分片和回收站
plugin/baidu/    百度授权、分片传输和文件管理
internal/        桌面应用配置读取及测试辅助工具
```

插件依赖核心，核心实现不反向导入插件。各模块的测试与实现放在一起。构建仍在仓库根目录执行。

## 构建与本地试用

需要 Go 1.25.5 或兼容的新版本。按 Git 提交恢复需要 Git。示例使用 Linux shell；Windows 用 `go build -trimpath -o kiln.exe .`，将 `./kiln` 换成 `./kiln.exe`。

```sh
go test ./...
go build -trimpath -o kiln .
./kiln mpm --help
./kiln mpm plugins
mkdir -p demo
printf 'sample' > demo/model.bin
./kiln mpm scan demo
./kiln mpm record @demo/model:v1 demo model.bin
./kiln mpm verify @demo/model:v1 demo
```

`record` 写入当前工作目录的 `manifests/`，不会自动上传。建议在自己的模型清单仓库运行，核对清单中路径可公开后再提交。仅有 Git 清单不能找回已丢失的文件。

## 网盘（可选）

使用自己的应用与账号。Windows 使用当前用户 DPAPI；Linux 先准备独立、妥善备份的随机 32 字节密钥（0400 或 0600，不是十六进制文本），以 `KILN_KEY_FILE` 指定其绝对路径，也可由 systemd 以 `kiln.key` 注入。**不要覆盖已有密钥**。本地凭据及上传会话使用独立的 `Kiln-MPM` 配置目录。不要把应用 JSON、授权记录、密钥或传输状态放进 Git。

```sh
# 仅 Linux 首次初始化（已存在请跳过创建）
export KILN_KEY_FILE="$HOME/.local/share/mpm/drive.key"
(umask 077; set -C; mkdir -p "$(dirname "$KILN_KEY_FILE")" && head -c 32 /dev/urandom > "$KILN_KEY_FILE")
```

- [Google Drive](https://developers.google.com/workspace/drive/api/quickstart/go)：启用 Drive API，使用桌面应用 OAuth JSON。默认申请整个 Drive 读写权限；浏览和下载可用 `--read-only`。外部测试应用的离线授权可能在 7 天后过期。
- [百度网盘](https://pan.baidu.com/union/)：在仓库外准备 JSON，包含 `AppName`、`AppKey`、`SecretKey`。默认设备码登录，根目录为应用目录；`--read-only` 是本机写保护。第三方接口的速度、配额和目录权限受平台政策影响，不保证官方客户端速度。

```sh
# 选择所需平台；交互登录使用本机浏览器
./kiln mpm login google gd --client /private/google-desktop.json
./kiln mpm login baidu bd --client /private/baidu-client.json
./kiln mpm accounts
./kiln mpm storage
./kiln mpm ls gd:/
./kiln mpm cp demo/model.bin gd:/
./kiln mpm restore @demo/model:v1 model.bin gd:/model.bin recovered.bin
```

`restore` 支持追加 `--ref <commit>`，前提是清单已提交。直接下载可用 `mpm cp REMOTE LOCAL --sha256 HEX`。断线优先重跑同一条命令；本地目标不得已存在，文件系统需支持硬链接。百度重要文件请按可信 SHA-256 独立回读验证。

`mpm remove gd:/model.bin` 只预览；需要移除时核对账号、文件名和大小，追加 `--confirm` 和预览返回的完整 `confirm` 值。Google 将本人拥有的指定文件送入回收站；百度仅支持应用目录绑定，按路径删除，勿并发改写该路径。不要假设一定可恢复。`empty-trash` 是清空 Google 账号整个个人回收站的独立危险命令，并非清理单个文件。`unlink` 只移除本地绑定。

## 本地与网盘比对 `compare`

`compare` 只读比对本地文件和已授权的远端文件，不上传、不删除、不覆盖。与本地版本清单 `verify`、账号检查 `check` 分开使用。默认仅请求网盘元数据，**不下载文件正文**。通过 `--ssh` 时复用本地授权会话，不经 SSH 中转文件。

```powershell
.\kiln.exe mpm compare .\model.safetensors bd:/models/model.safetensors
.\kiln.exe mpm --ssh my-host compare .\model.safetensors bd:id:FILE_ID
.\kiln.exe mpm --ssh my-host compare .\models bd:/models/ --recursive
.\kiln.exe mpm compare .\model.safetensors gd:/model.safetensors --download
```

- **百度**：先按路径或 ID 定位，再按授权路径请求 `filemetas` 的 `blocks=1`，复核 ID、大小等信息。仅当分片数量和摘要格式完整时逐片检查。按长度与分片数识别 4、8、16、32 MiB 布局（单片按可覆盖文件的最小宽度），包括不足一片的尾块。整文件 `md5` 只作版本线索。`block-md5` 用于检测意外损坏，不是独立的整文件 SHA-256 证明；4 和 32 MiB 已实网验证，8 和 16 MiB 已用本地样本验证。
- **Google Drive**：使用普通文件的 `sha256Checksum`。原生文档与快捷方式不自动导出或跟随。
- **`--recursive`**：按相对路径区分大小写，仅比对文件，忽略空目录。不跟随本地符号链接；重名或不安全路径报错。目录枚举不是原子快照，比对时避免其他程序改写。
- **`--download`**：显式要求对等长的普通文件流式回读并计算 SHA-256，不创建权重副本。`downloadedFileBytes` 统计正文，不含元数据。摘要不足不会自动触发下载。
- 输出状态为 `match`、`different`、`local-only`、`remote-only` 或 `unverified`。`localSha256` 是本地计算值。退出码 **0** 表示有文件且全部匹配，**2** 表示有差异、未核实或没有可比文件，**1** 表示参数、网络、权限或文件变化等错误。不要仅凭命令产生 JSON 就判断匹配。
- 有稳定版本信息时，成功记录存入用户配置目录下的 `Kiln-MPM/verified/`。若云端摘要不可用但账号、文件 ID、版本、长度与本地 SHA-256 均对应历史记录，报告可附 `previouslyVerified: true`，仍为 `unverified`。历史记录不代替本次内容校验。

## 内置插件

`KILN_DISABLE_PLUGINS=baidu` 可运行时关闭百度，多个 ID 用逗号分隔。编译时可使用 `-tags no_baidu`、`-tags no_google` 或 `-tags no_baidu,no_google` 裁剪。新增后端在 `plugin/` 添加包，注册 `core.StoragePlugin` 并在 `main.go` 引入后重新编译，不支持在此独立版本中加载外部可执行插件。

## 百度分段策略与传输实测

**无需手动选择会员等级。** 新上传或符合并行条件的下载达到 32 MiB 时，MPM 使用已登录账号调用[百度用户信息接口](https://pan.baidu.com/union/doc/基础网盘服务/获取用户信息/获取用户信息/)，按 `vip_version=v2` 返回的 `vip_type` 自动选段。SVIP 各等级使用同一策略，不需要填写等级数字，也不需要安装客户端才能识别。

| 百度身份（API `vip_type`） | 新上传分片 | 下载 Range 段长 | 单文件上传上限（平台标称） |
|---|---:|---:|---:|
| 普通 / 未能确认 | 4 MiB | 4 MiB | 4 GB |
| VIP（1） | 16 MiB | 16 MiB | 10 GB |
| SVIP（2） | 32 MiB | 32 MiB | 20 GB |

[百度上传规则](https://pan.baidu.com/union/VIPdocs/Blkhx4p5s)规定的是上传上限，**下载段长是 MPM 的选择**，不是平台速率承诺。32 MiB 起的大文件默认最多双路；小文件直接串行。只有具备校验摘要或版本标识且剩余数据超过一段时才并行下载。无法确认会员时，超过普通上传上限的文件不冒险提交。续传沿用记录中的分片，早期断点按旧规则恢复。下载按序写入；若 CDN 忽略或拒绝指定范围则退回串行。`KILN_PAN_SERIAL=1` 可关闭并发。并行不会改变账号权益。

### 历史基线（MiB/s）

| 场景 | 百度上传 | 百度下载 | Drive 上传 | Drive 下载 |
|---|---:|---:|---:|---:|
| 家庭 Wi-Fi · 64 MiB | 1.10 | 1.31 | 0.79 | 0.23 |
| 美国 VPS · 16 MiB | 1.94 | 1.01 | 8.30 | 10.36 |
| 美国 VPS · 1 GiB + 137 B | 5.20 | 1.38 | 19.22 | 27.06 |

```text
美国 VPS · 1 GiB + 137 B（每格约 1 MiB/s）
百度上传   █████                        5.20
百度下载   █                            1.38
Drive 上传 ███████████████████         19.22
Drive 下载 ███████████████████████████ 27.06
```

以上为 2026-12-30 至 31 日原核心的单次历史观测，含 API 与校验时间；两家均通过 SHA-256 回读。百度 1 GiB 当时使用 4 MiB 分片、双路上传、单流下载，**不是新版 32 MiB 分段跑分**。网络、地区、客户端和权益不同，结果不可直接外推。

### 与官方客户端搭配

如果手机或电脑已经安装百度网盘，可直接在**要保存文件的设备**上用官方 App 或桌面客户端下载，无需在 VPS 上安装。官方客户端是可选的，MPM 不读取它的 Cookie，也不远程控制下载。

- **电脑**：下载完成后运行 `kiln mpm scan DIR` 计算指纹；已有清单且相对路径匹配时，运行 `kiln mpm verify @author/model:version DIR` 核验。
- **手机**：直接在官方 App 取件即可。要用 MPM 验证，请将文件导出到装有 MPM 的 Windows / Linux 设备；目前没有移动端自动登记功能。

## 许可

[MIT](LICENSE)

## SSH 借权直传

本地执行 `mpm --ssh HOST` 子命令。HOST 是本机 OpenSSH 配置里的主机别名，必须已验证主机密钥并能非交互登录。首次部署见下文。示例（Windows）：

```powershell
.\kiln.exe mpm --ssh my-host ls bd:/
.\kiln.exe mpm --ssh my-host cp .\model.safetensors bd:/
.\kiln.exe mpm --ssh my-host cp bd:id:FILE_ID .\model.local --sha256 HEX
.\kiln.exe mpm --ssh my-host storage main
```

支持 `ls`、`stat`、`mkdir`、`cp`、`compare`、`storage ALIAS`，不带 `--ssh` 保留原行为。SSH 只携带账号别名、一次性请求标识和授权响应，文件、分片、断点和回读走本机，远端不可用时不切回本地账号。恢复时重复相同的 SSH 命令。Google 访问受限时给本地进程设置 `HTTPS_PROXY`。

远端在 SSH 用户的 `~/.local/bin/mpm-lease` 安装权限 0700 的脚本，调用持有原凭证库的同一版本和配置命名空间（完整版 `Kiln`，独立版 `Kiln-MPM`）。普通 Linux 示例，路径按现有配置替换：

```sh
#!/bin/sh
export KILN_KEY_FILE="$HOME/.local/share/kiln-keys/mpm.key"
exec "$HOME/.local/bin/kiln" mpm _ssh-lease
```

使用 systemd 加密凭证时由 `systemd-run --quiet --pipe --wait --collect` 按需注入 `kiln.key`，并传入原 `XDG_CONFIG_HOME`。保留标准输入输出管道，不记录、转发或手动打印内部响应。不需要常驻服务和额外端口。

### 本地 SSH 授权会话

第一次访问时按需启动本地助手，同一版本配置、SSH 主机和网盘别名共用内存会话。下一条命令直接复用，普通本地登录不受影响。无需手动启动，不开 TCP 端口。会话仅保留在本机用户配置目录下的私有套接字所连接的进程内，锁文件不含令牌。

- 从会话启动算起，最多 **24 小时**。最后一个上传任务结束（包括取消或程序中断）后 **1 小时**没有新上传就自动退出。并发上传按最后一个结束计算。只有查询或下载时从会话启动计时，它们不延长空闲期。
- 关闭会话会取消当前网盘请求；结束单条 CLI 命令仅结束该任务。下次主动执行传输命令会重新借权，断点数据沿用现有机制。`status` 和 `close` 不会启动新会话。
- 只在可信电脑上使用。限制针对本地 MPM 会话，不修改或撤销平台 OAuth 授权；令牌临近到期时向原 SSH 主机按需续取，不延长上述时间。百度只读标记为客户端限制，此类账号不出借令牌。

```powershell
.\kiln.exe mpm --ssh my-host session status bd
.\kiln.exe mpm --ssh my-host session close bd
```

`active` 表示是否开启，`uploads` 为当前上传数，`deadline` 是按当前状态预计的关闭时间。不同账号分别管理，Google 使用对应的别名。
