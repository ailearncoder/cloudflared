# 本机 Cloudflare Tunnel 切换 SOCKS5 代理记录

> 日期：2026-12-10
> 主机：hzj-LEGION-REN9000K-34IAS（linux/x86_64）
> 目标：让 `cloudflared tunnel run` 的全部出站流量（边缘连接、DNS、控制面）走 `127.0.0.1:10808` 的 SOCKS5 代理

## 背景

原服务直连 Cloudflare 边缘，日志中反复出现 `failed to accept QUIC stream: timeout: no recent network activity`，
出站 UDP 不稳定。本机已有可用的 SOCKS5 代理（`127.0.0.1:10808`），把隧道切换为走代理 + HTTP/2。

## 代码改动（分支 edge-socks5-proxy）

在 cloudflared 源码上新增出站代理能力，共 2 个 commit：

1. **8412aaf** `tunnel: support routing edge and control-plane traffic through a SOCKS5 proxy`
   - 新增 `--edge-socks5-proxy` flag（另支持 `ALL_PROXY` / `HTTPS_PROXY` 环境变量回退）
   - 新增 `edgetransport` 包：SOCKS5/direct dialer + DoH resolver（基于已有的 `golang.org/x/net/dns/dnsmessage`，无新依赖）
   - 覆盖路径：边缘 HTTP/2 连接、边缘 DNS 发现（SRV/A/AAAA 走 DoH）、feature-selector TXT、bootstrap 元数据、自动更新检查+下载
   - 代理开启时强制 HTTP/2（SOCKS5 无法转发 UDP/QUIC）
   - 无代理时行为完全不变（直连 + 系统 DNS + `HTTP(S)_PROXY`）

2. **8ba7b31** `tunnel: expose --edge-socks5-proxy on the tunnel run subcommand`
   - 修复 flag 只在顶层 `tunnel` 命令注册、`tunnel run` 子命令不识别的问题

## 2026-12-22 更新：TOPBOT 版本栏显示为 `—`

隧道健康、4 条连接就绪，但控制台版本栏显示为 `—`。原程序的 `--version` 输出为
`DEV (built unknown)`，运行中进程的 `build_info` 也显示 `version="DEV"`。
首次部署直接执行了 `go build`，没有通过链接参数写入版本和构建时间。
[`main.Version`](../cmd/cloudflared/main.go) 默认是 `DEV`，
[注册连接时](../client/config.go) 会把该值放入 `ClientInfo.Version`。SOCKS5 分支沿用这一逻辑。

本次部署的源码为 `edge-socks5-proxy` 分支的 `a7e14bd2`，基于上游 `2026.12.2`。
升级后通过新的 SSH 连接确认 `build_info` 显示 `2026.12.2`，4 条 HTTP/2 连接均已就绪。
用户已确认 Cloudflare 控制台中 TOPBOT 的版本栏从 `—` 恢复为 `2026.12.2`。此次只替换程序，未修改服务配置。
升级前的代理版备份为 `/var/backups/cloudflared.pre-a7e14bd2-20261222T075153Z`。

### 构建带版本号的程序

在仓库根目录执行。[Makefile](../Makefile) 默认通过 `git describe` 取版本，
没有匹配的标签时会得到提交哈希。先核对 [RELEASE_NOTES](../RELEASE_NOTES)
首行与分支基于的上游版本一致，再显式传入 `VERSION`。另记下提交号和校验和，以区分同版本的自编译程序。

```bash
set -e
git log -1 --oneline
version=$(head -n 1 RELEASE_NOTES)
[[ "$version" =~ ^[0-9]{4}\.[0-9]+\.[0-9]+$ ]]
make cloudflared TARGET_OS=linux TARGET_ARCH=amd64 \
  VERSION="$version" DATE="$(date -u '+%Y-%m-%d-%H:%M UTC')"
./cloudflared --version
./cloudflared tunnel run --help | grep -F -- '--edge-socks5-proxy'
sha256sum ./cloudflared
```

### 通过这条隧道远程升级

1. 把新程序传到目标机的临时目录，核对 SHA-256、版本和代理参数。保留当前可用的代理版备份，避免覆盖首次迁移前的 `.bak`。
2. SSH 依赖该隧道时，直接执行 `systemctl stop cloudflared` 会切断后续操作。在目标机用 `systemd-run` 启动独立升级任务，在 `/usr/bin` 内暂存并校验程序，原子重命名替换后重启服务。
3. 升级任务应包含超时回滚。本次等待 3 分钟，只有外部重新建立 SSH、核对新版本和代理连接，并且目标机确认运行中程序的校验和及 `/ready` 正常，才保留新程序。超时则恢复备份并重启。下方检查命令仅用于验证，不能自动回滚。

在新 SSH 会话中检查运行状态。指标端口以本次启动日志中的 `Starting metrics server` 为准，TOPBOT 本次为 `20241`。

```bash
systemctl is-active cloudflared.service
pid=$(systemctl show cloudflared.service -p MainPID --value)
journalctl -u cloudflared.service "_PID=$pid" --no-pager -o cat |
  grep -E 'Version .*Checksum|Starting metrics server|Routing edge connections|Registered tunnel connection'
curl --noproxy '*' -fsS http://127.0.0.1:20241/metrics |
  grep -E '^(build_info\{|cloudflared_tunnel_ha_connections )'
curl --noproxy '*' -fsS http://127.0.0.1:20241/ready
```

## 2026-12-10 首次迁移记录

以下记录仅用于追溯。原构建命令会生成 `DEV` 版本，后续升级请用上面的构建步骤。

### 首次构建

```bash
docker run --rm --network host -e http_proxy -e https_proxy \
  -v "$(pwd)":/src -v /tmp/cfd-build:/out -w /src golang:1.27 \
  sh -c 'go build -mod=readonly -buildvcs=false -o /out/cloudflared github.com/cloudflare/cloudflared/cmd/cloudflared'
```

产物：`/tmp/cfd-build/cloudflared`（linux/amd64，约 40MB）

验证：`go build -buildvcs=false ./...`、受影响包的 `go test`、`go vet`、`gofmt` 全部通过；
并实机冒烟测试确认经代理注册 `protocol=http2` 连接成功。

### 首次本机部署（仅限本地控制台或独立管理通道）

```bash
# 1. 备份原二进制
cp /usr/bin/cloudflared /usr/bin/cloudflared.bak

# 2. 停止服务（替换运行中的二进制会报 Text file busy）
systemctl stop cloudflared

# 3. 替换二进制
cp /tmp/cfd-build/cloudflared /usr/bin/cloudflared
chmod 755 /usr/bin/cloudflared

# 4. 备份并修改 systemd unit
cp /etc/systemd/system/cloudflared.service /etc/systemd/system/cloudflared.service.bak
# ExecStart 变为：
#   /usr/bin/cloudflared --no-autoupdate tunnel run --token-file /etc/cloudflared/token \
#   --edge-socks5-proxy socks5://127.0.0.1:10808

# 5. 重载并启动
systemctl daemon-reload
systemctl start cloudflared
```

### 首次迁移后的状态

- 服务：`cloudflared.service`，`active (running)`
- 主进程：`/usr/bin/cloudflared --no-autoupdate tunnel run --token-file /etc/cloudflared/token --edge-socks5-proxy socks5://127.0.0.1:10808`
- 边缘连接：4 条 `protocol=http2`（lax05/lax07/lax09/lax13）经代理注册成功
- 预检全部 PASS（DNS、QUIC、HTTP/2、Cloudflare API）
- 代理连通性已验证：`127.0.0.1:10808` 接受 SOCKS5（无认证），可 CONNECT 到 1.1.1.1:443，DoH 返回 TXT 记录

## 已知说明 / 注意事项

1. **QUIC 不可用**：SOCKS5 只转发 TCP，代理模式下强制 HTTP/2。原 QUIC 连接已由 HTTP/2 取代。
2. **服务启动曾报 TimeoutStartSec=15 超时**：`Type=notify` 下启动含 DoH 预检超过 15s，systemd 误报一次失败，但服务实际正常启动。建议将 unit 中 `TimeoutStartSec` 调大（如 45s）。
3. **代理必须保持存活**：10808 代理若不可达，连接会断开并重试。建议对代理做监控。
4. **回滚首次迁移**（恢复直连程序和旧配置，仅限本地控制台或独立管理通道）：
   ```bash
   systemctl stop cloudflared
   cp /usr/bin/cloudflared.bak /usr/bin/cloudflared
   cp /etc/systemd/system/cloudflared.service.bak /etc/systemd/system/cloudflared.service
   systemctl daemon-reload
   systemctl start cloudflared
   ```

## 涉及文件清单

**代码**（2 commit，14 个文件 + 新包 `edgetransport/`）：
`README.md`、`bootstrap/client.go`、`cmd/cloudflared/flags/flags.go`、`cmd/cloudflared/tunnel/cmd.go`、
`cmd/cloudflared/tunnel/configuration.go`、`cmd/cloudflared/tunnel/subcommands.go`、
`cmd/cloudflared/updater/{update,workers_service,workers_update}.go`、`edgediscovery/allregions/discovery.go`、
`edgediscovery/dial.go`、`features/selector.go`、`prechecks/probes.go`、`supervisor/{supervisor,tunnel}.go`

**文档**：
`docs/edge-socks5-proxy.md`（功能使用说明）、`docs/tunnel-socks5-proxy-migration.md`（本文件，本次切换记录）

**本机备份**：
`/usr/bin/cloudflared.bak`、`/etc/systemd/system/cloudflared.service.bak`
