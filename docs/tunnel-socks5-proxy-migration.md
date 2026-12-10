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

## 构建

```bash
docker run --rm --network host -e http_proxy -e https_proxy \
  -v "$(pwd)":/src -v /tmp/cfd-build:/out -w /src golang:1.27 \
  sh -c 'go build -mod=readonly -buildvcs=false -o /out/cloudflared github.com/cloudflare/cloudflared/cmd/cloudflared'
```

产物：`/tmp/cfd-build/cloudflared`（linux/amd64，约 40MB）

验证：`go build -buildvcs=false ./...`、受影响包的 `go test`、`go vet`、`gofmt` 全部通过；
并实机冒烟测试确认经代理注册 `protocol=http2` 连接成功。

## 本机部署（root 操作）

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

## 当前状态

- 服务：`cloudflared.service`，`active (running)`
- 主进程：`/usr/bin/cloudflared --no-autoupdate tunnel run --token-file /etc/cloudflared/token --edge-socks5-proxy socks5://127.0.0.1:10808`
- 边缘连接：4 条 `protocol=http2`（lax05/lax07/lax09/lax13）经代理注册成功
- 预检全部 PASS（DNS、QUIC、HTTP/2、Cloudflare API）
- 代理连通性已验证：`127.0.0.1:10808` 接受 SOCKS5（无认证），可 CONNECT 到 1.1.1.1:443，DoH 返回 TXT 记录

## 已知说明 / 注意事项

1. **QUIC 不可用**：SOCKS5 只转发 TCP，代理模式下强制 HTTP/2。原 QUIC 连接已由 HTTP/2 取代。
2. **服务启动曾报 TimeoutStartSec=15 超时**：`Type=notify` 下启动含 DoH 预检超过 15s，systemd 误报一次失败，但服务实际正常启动。建议将 unit 中 `TimeoutStartSec` 调大（如 45s）。
3. **代理必须保持存活**：10808 代理若不可达，连接会断开并重试。建议对代理做监控。
4. **回滚**（备份文件均在）：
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
