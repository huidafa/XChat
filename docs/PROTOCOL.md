# XChat 协议与实现说明

本文描述 `internal/core` 实际实现的协议。它是**实现文档**而不是 RFC；协议版本为 `qingchat/1`（`protocol.Version = 1`）。

> 品牌兼容性说明：XChat 由 QingChat（轻聊）更名而来。为避免破坏已有局域网节点互通与未完成续传，线上标识、证书前缀与临时目录继续使用旧名：`AppID` / `ALPN = qingchat/1`、证书 `CN = "QingChat " + NodeID`、发现报文前缀 `qingchat-announce-v1\n`、分片目录 `<下载目录>/.qingchat/parts/`。界面、可执行文件、默认数据目录（`%APPDATA%\XChat`）与日志文件（`xchat.log`）已改为 XChat；下文中的 `QingChat` 字样只出现在这些兼容性线上常量里。

## 1. 标识与加密身份

- 每台设备首次启动生成 Ed25519 密钥对，私钥种子保存在数据目录 `identity.json`。
- 节点标识：`NodeID = hex(SHA-256(pubkey)[:16])`，32 个十六进制字符。
- 证书：自签 X.509 v3，Ed25519；`CN = "QingChat " + NodeID`；密钥用途同时包含 ServerAuth 与 ClientAuth；有效期 2020-01-01 至 2055-01-01（不参与信任判断）。
- 所有 QUIC 连接使用 TLS 1.3，ALPN `qingchat/1`，**双向认证**：
  - 客户端：`InsecureSkipVerify=true` + 自定义 `VerifyPeerCertificate`（自签校验、Ed25519 公钥、CommonName 与 NodeID 一致）；
  - 服务端：`ClientAuth=RequireAnyClientCert` + 同一套自定义校验；
  - 禁用会话票据，确保每次握手都出示并校验证书。
- 信任：首次见到一个 NodeID 时记录其公钥（TOFU）；之后 `contacts.json` 中的公钥不可改变。`store.UpsertContact` 拒绝同 NodeID 不同公钥。

## 2. 端口

| 用途 | 传输 | 默认端口 |
|---|---|---|
| QUIC（控制、消息、文件） | UDP | 24256 |
| 局域网发现广播 | UDP | 24255 |

两者都可以在 `config.json` 或命令行覆盖；所有节点的 QUIC 端口可以不同（通过发现报文的 `port` 字段和 `hello` 获知），但同网段自动发现要求发现端口一致。种子地址不写端口时使用**本机配置的 QUIC 端口**。

## 3. 局域网发现（UDP 24255）

### 3.1 报文

UDP 数据报直接是一个 UTF-8 JSON 对象（上限 16 KiB）：

```json
{
  "app": "qingchat/1",
  "id": "<NodeID>",
  "pk": "<base64raw Ed25519 pubkey>",
  "name": "Alice",
  "port": 24256,
  "ts": 1766200000000,
  "nonce": "<16 hex chars>",
  "reply": false,
  "leave": false,
  "sig": "<base64raw Ed25519 signature>"
}
```

签名内容：

```text
"qingchat-announce-v1\n" + JSON(marshal(announcement with sig=""))
```

Go 结构体字段顺序固定，`omitempty` 字段在双方重新序列化时一致。收包校验：

1. `app == "qingchat/1"`，`id != self`，`ts` 在本地时间 ±24 小时内；
2. `port ∈ [1,65535]`，`nonce` 长度 8..128；
3. `pk` 解码为 32 字节 Ed25519 公钥且 `DeriveNodeID(pk) == id`；
4. `sig` 为 64 字节且 `ed25519.Verify(pk, signingBytes, sig)` 通过。

未通过校验的报文直接丢弃。`leave=true` 仅表示对方离开，不立即断连（由 QUIC 连接状态决定在线）。

### 3.2 发送与接收

- 启动后立即广播一次，之后每 `8s + [0,1.5s)` 抖动广播一次。
- 目标：`255.255.255.255:发现端口` + 每个启用网卡的 IPv4 定向广播地址，去重。
- UDP 套接字开启 `SO_BROADCAST`，绑定 `0.0.0.0:发现端口`。
- 收到有效 `online` 报文后：
  - **若已是通讯录中的联系人**（此前已通过双向验证）：更新 `Name`、`PublicKey`、`Addr = 来源IP + 报文.port`、`LastSeen = now`，清理同端点旧离线身份并通知 UI；
  - **若是尚未见过的 NodeID**：**不再凭广播直接写入通讯录**，只把 `Addr = 来源IP + 报文.port` 登记为 2 分钟 TTL 的内存拨号提示（复用 `pexHints`），防止只能单向收到广播、QUIC 聊不通的节点变成离线幽灵好友；
  - 立即触发对该地址的 QUIC 拨号；只有完成 QUIC + `hello` 握手并通过双向 `ping`/`pong` 探针验证（见第 10 节），才写入通讯录、解除删除抑制并广播在线 PEX；
  - 若 `reply=false` 且 30 秒内未回复过该节点且当前未连接，则延迟 15~75 ms 后向来源 `IP:来源端口` 单播回一条 `reply=true` 的签名 Announcement（帮助单向广播丢包的环境）。
- 退出时发送一条 `leave=true` 的告别报文（不保证送达）。

## 4. 邻居交换（PEX）与拨号

### 4.1 PeerRecord

```json
{
  "id": "<NodeID>",
  "name": "Carol",
  "pk": "<base64raw pubkey>",
  "addr": "192.168.2.20:24256",
  "seen": 1766200000000
}
```

连接通过双向消息探针验证后双方立即互发 `peers` 帧：**只包含当前在线的联系人**（存在已通过双向验证的 QUIC 连接），不含对方、自己、无地址/无公钥的记录，最多 128 条，`seen` 取发送时的当前时间。发现新的在线联系人时也会尝试向其他已连接节点发送更新后的列表。

收到 `peers` 时校验：`pk` 与 `id` 匹配、地址可规范化、联系人公钥未冲突；并过滤远端（非回环）发送方给出的、指向本机回环地址或本机网卡 IP 的记录。**PEX 记录绝不直接落盘联系人**：对尚未连接的地址只在内存登记一个 2 分钟 TTL 的拨号提示（`pexHints`）并唤醒拨号循环。连接验证通过后，在线邻居出现在内存在线列表中（`Peers()`），是否写入 `contacts.json` 取决于是否为持久好友（见第 10.5 节）。拨不通或离线的节点不会出现在列表里，因此新安装不会复制其他节点的离线/旧测试联系人。不把刚收到的记录再次转发（防止环路；节点真正连上后会自然交换各自的在线列表）。同机多实例自动化测试的回环发送方仍可交换 `127.0.0.1` 记录（拨号提示，不是联系人）。

### 4.2 拨号

- 维护循环每秒检查：配置的 `seeds`、最近 24 小时内见过的联系人、存在未完成外发文字/文件消息的联系人、它们记录的地址，以及未过期的 PEX 拨号提示（2 分钟 TTL；收到新 PEX 会刷新）。
- 按地址去重，单地址同一时间只允许一个拨号；失败后指数退避 `2,4,8,16,32,64s`（上限 60s），成功清零。
- 成功拨号后记录 `dialNodes[addr] = NodeID`，即使种子写的是主机名，只要对应节点仍在线就不会重复拨号。
- 拨号流程：`quic.DialAddr(6s 超时)` → 校验证书得 NodeID（自连则拒绝）→ 打开双向控制流 → 发送 `hello` → 读取并校验 `hello_ack` → 注册连接并启动双向探针验证（见第 10 节），验证通过后才写入通讯录并视为在线。
- 入站流程：`Accept` → 校验证书 → 接受首个双向控制流并限时读取 `hello` → 回 `hello_ack` → 注册连接并启动双向探针验证，验证通过后才写入通讯录并视为在线。

### 4.3 重复连接裁决

双方同时拨号时，约定 **NodeID 字典序较小的一方作为发起方**：

- 新连接的方向符合首选发起方且旧连接不是首选 → 用新连接替换旧连接；
- 否则关闭新连接，保留旧连接。

被替换连接的读循环退出时不会触发“对端下线”清理（只有从 `conns` 中实际删除当前连接才会重置传输状态）。

## 5. QUIC 控制流

每个对端连接上，由发起方打开第一条双向流作为永久控制流；其上使用：

```text
uint32 大端长度 N (1 ≤ N ≤ 4 MiB) + N 字节 UTF-8 JSON Envelope
```

控制写操作由一个 writeLoop 串行化（发送队列容量 512，写超时 20s）；长时间写不出去会主动断开连接以便上层恢复。读循环在独立 goroutine 中串行处理。QUIC 配置：

```text
HandshakeIdleTimeout = 5s
MaxIdleTimeout       = 30s
KeepAlivePeriod      = 10s
Initial/Max Stream Receive Window     = 1 MiB / 16 MiB
Initial/Max Connection Receive Window = 2 MiB / 64 MiB
MaxIncomingStreams / UniStreams       = 128 / 128
```

### 5.1 Envelope 字段

```go
type Envelope struct {
    Type string `json:"t"`

    Proto    int    `json:"proto,omitempty"` // hello / hello_ack
    NodeID   string `json:"id,omitempty"`
    Name     string `json:"name,omitempty"`
    QUICPort int    `json:"port,omitempty"`

    MsgID string   `json:"mid,omitempty"` // text
    Text  string   `json:"text,omitempty"`
    TS    int64    `json:"ts,omitempty"`
    IDs   []string `json:"ids,omitempty"` // ack / read

    Peers []PeerRecord `json:"peers,omitempty"`

    TransferID  string `json:"fid,omitempty"`  // file_* / file_data
    FileName    string `json:"fname,omitempty"`
    FileSize    int64  `json:"fsize,omitempty"`
    FileModTime int64  `json:"fmtime,omitempty"`
    SHA256      string `json:"sha256,omitempty"`
    Offset      int64  `json:"offset,omitempty"`
    OK          bool   `json:"ok,omitempty"`
    Error       string `json:"err,omitempty"`
}
```

### 5.2 消息类型

| Type | 方向 | 字段 | 语义 |
|---|---|---|---|
| `hello` | 拨号方 → 监听方 | `proto,id,name,port` | 控制流首帧；`id` 必须等于 TLS 证书 NodeID |
| `hello_ack` | 监听方 → 拨号方 | 同上 | 同意协议版本（当前必须为 1）并返回自身信息 |
| `text` | 双向 | `mid,text,ts` | 文字消息；文本 ≤ 32768 Unicode 字符且 ≤ 256 KiB |
| `ack` | 接收方 → 发送方 | `ids` | 已持久化文字消息的回执（送达） |
| `read` | 阅读方 → 发送方 | `ids` | 会话被打开并标记已读的回执 |
| `ping` | 双向 | `mid`（随机 token） | 双向消息通路探针：收到后立即回 `pong`（带回同一 `mid`） |
| `pong` | 双向 | `mid`（随机 token） | 探针回应；与本地发出的 token 匹配且连接仍是当前连接时判定双向可通 |
| `peers` | 双向 | `peers` | PEX 节点记录 |
| `profile` | 双向 | `name` | 昵称变更通知 |
| `file_offer` | 发送方 → 接收方 | `fid,fname,fsize,fmtime,sha256` | 文件报价 |
| `file_accept` | 接收方 → 发送方 | `fid,offset` | 接受并从 `offset` 续传 |
| `file_reject` | 接收方 → 发送方 | `fid,err` | 拒绝接收（协议已支持，当前 UI 不主动发） |
| `file_data` | 单向流首帧 | `fid,offset` | 数据流头部；随后为原始文件字节 |
| `file_done` | 接收方 → 发送方 | `fid,ok,err` | 接收方校验并落盘后的最终结果 |
| `file_cancel` | 发送方 → 接收方 | `fid,err` | 发送方永久失败/中止 |

未知 Type 被忽略。非法长度或 `mid/fid` 不合法（需要 8..64 位十六进制/`-`/`_`）的帧被忽略。

### 5.3 文字消息状态

发送方：

```text
SendText → 持久化(out, pending) → 若在线则发送 text；否则等待
收到 ack   → pending/空 → delivered
收到 read  → delivered/pending → read
对端重连   → 所有非 delivered/read 的外发文字重新发送
```

接收方：

- 以 `mid` 去重：收到已存在且同方向/同发送者的文字，仅重发 `ack`；
- 新消息持久化为 `in, read=false`，然后发送 `ack`；
- UI 打开会话且窗口可见时调用 `MarkRead(peerID)`：把该会话所有未读入站消息置 `read=true` 并持久化，发送 `read(ids)`；
- 窗口隐藏到托盘时不标记已读，以便未读徽标和托盘通知正常工作。

### 5.4 文件状态机

发送方文件状态：

```text
preparing ──(hash 完成)──▶ waiting ──(在线)──▶ offering ──(accept)──▶ transferring ──(字节发完)──▶ verifying
                             ▲                    │                          │                        │
                             └── 连接断开/流错误 ──┴──────────────────────────┴──── done(ok) / failed ─┘
```

接收方文件状态：

```text
pending_accept ──(自动接收 / 用户点击)──▶ accepted ──(offer/accept)──▶ waiting_data ──(流开始)──▶ receiving ──(完整+校验)──▶ done
       ▲                                                                  ▲                         │
       └──────────────────── 失败后重新报价重置 ─────────────────────────────┴── 网络中断保留 .part ────┘
```

关键实现点：

- **报价重试**：发送方对 `offering` 每 5 秒重发 `file_offer`；`verifying` 超过 8 秒未收到 `file_done` 会退回 `offering` 重发报价。接收方对已完成传输的重复报价直接重发 `file_done(ok=true)`。
- **偏移协商**：接收方每次根据 `<下载目录>/.qingchat/parts/<fid>.part` 的实际长度决定 `file_accept.offset`；若长度等于文件大小，则异步校验完整分片，校验通过直接完成，失败则删除分片后重新接受。
- **流绑定**：`file_accept` 只发送给当前活跃连接；`inStates[fid]` 记录期望偏移与 `active` 标志，拒绝或丢弃偏移不匹配/并发重复数据流。
- **流内数据**：`file_data` 帧头后是恰好 `FileSize - offset` 字节原始数据。接收方先 `Truncate(offset)` 再追加；每 120ms 更新内存进度并通知 UI；持久化只发生在状态转换与最终完成，避免高频写盘。
- **完成校验**：接收方对完整 `.part` 重新计算 SHA-256；一致才 `os.Rename` 到唯一最终文件名（跨卷/重命名失败时退化为复制+删除）、`fsync` 完成，再回 `file_done(ok=true)` 并置 `done`。不一致时删除坏分片、置 `failed` 并回 `file_done(ok=false)`。
- **断开处理**：连接被移除时，发送方该对端所有 `outStates` 被删除并置 `file_waiting`；接收方的流读错误保留 `.part`，置 `waiting_data` 并持久化当前字节数。重连后 `resumePendingForPeer` 自动重新报价/接受。
- **重启恢复**：`recoverPending` 在启动时规范化未完成状态：发送方未完成且源文件存在则重新计算哈希（如缺失）并排队报价；接收方 `receiving` → `waiting_data`；已完成/失败/取消保持。
- **永久失败**：源文件读取错误、源文件消失、接收方写盘错误、校验失败等置 `failed`；发送方读失败还会发 `file_cancel` 通知接收方。文件卡片点击可重试（`RetryFile` / `AcceptFile`）。
- **限制**：当前仅支持普通文件，多选逐个建立消息与传输；单次数据流缓冲区 256 KiB；文件名清洗为 Windows 安全基础名并截断到 160 字符左右（保留扩展名）。

## 6. 持久化格式

### 6.1 `history.jsonl`

每行一个 `ChatMessage` 的完整快照（JSON）。加载时按行扫描，同 `ID` 的后写行覆盖先写行；内存中按首次出现的 `ID` 保持顺序，读取时按 `Timestamp` 稳定排序。每次新增、回执、状态转换都会 `Write + fsync`（进度不落盘）。损坏的行会被跳过并记录日志。该文件只追加，不自动压缩。

### 6.2 `contacts.json` / `config.json`

`contacts.json` 是所有联系人的数组；`config.json` 是单个对象。两者通过“写临时文件 → Sync → Rename”原子替换，写入前会去除用户可能添加的 UTF-8 BOM。配置损坏时会重命名为 `config.json.bad-<时间>` 并使用默认值。

## 7. 安全边界与限制

- UDP 发现报文为明文（含昵称、NodeID、公钥、地址与端口），广播范围内的设备均可看到；不包含聊天内容或文件。
- TOFU 无法防御“首次接触时已被中间人冒充”的场景；如需更强身份保证，应在带外核对 NodeID/公钥指纹。
- 任意能完成 QUIC 认证握手且通过双向 `ping`/`pong` 探针验证的设备都会成为联系人；仅凭广播或仅握手但双向探针不通的设备不会写入通讯录。当前没有黑名单/拒绝列表（但有删除离线好友的抑制名单）。
- 无中心服务器意味着离线消息只在本机排队，发送方离线期间无法接收；也没有跨设备的已读/历史同步。
- 依赖操作系统 UDP 路由与防火墙配置；没有实现 NAT 穿透、中继、TCP 回退或 IPv6。

## 8. 客户端侧补充：网段发现、历史清理与截图

以下能力都建立在现有线上协议之上，不新增或修改 `protocol.Envelope` 类型与端口。

### 8.1 IPv4 网段批量发现（飞秋式）

- `config.seeds` 中的一行可以是单个地址，也可以是 IPv4 网段/范围：`192.168.2.0/24`、`192.168.2.*`、`192.168.2.1-254`、`192.168.2.1-192.168.2.254`，并可追加 `:port`；未写端口时沿用本机 `quic_port`（与单个种子不写端口的行为一致）。
- 合法网段由 `internal/core/ranges.go` 展开：CIDR 与末位通配跳过网络/广播地址（`.1–.254`）；显式范围包含首尾。单个网段上限 1024 个目标，全部网段合计上限 2048 个目标。
- `rangeScannerLoop` 独立于普通好友拨号循环：每轮间隔 15 秒（启动后约 0.7 秒首扫，`UpdateSettings` 更改网段时立即唤醒），最多 32 个并发探测，每个目标 1.2 秒总预算，用 `dialAndHandshakeWithTimeout` 完成完整的 TLS 1.3 + hello 认证握手。`registerConn` 成功后仍须通过第 10 节的双向探针验证才走 `onPeerConnected`（写入联系人并触发 `peers` PEX）；已连接或正在拨号的地址会被跳过，反复扫描不会打断健康会话。
- 网段只影响“去哪里拨号”，线上的发现报文、hello、PEX、文字/文件传输与离线补发语义完全不变。

### 8.2 清空本地聊天记录

- `Service.ClearHistory()` 在 `fileMu` 保护下检查传输状态：若存在 `phase == "sending"` 的出站状态或 `active == true` 的入站状态（正在收发字节或校验完整分片），返回 `ErrTransferInProgress`；否则清空 `outStates` / `inStates`，调用 `Store.ClearHistory()`。
- `Store.ClearHistory()` 关闭 append 句柄，通过 `writeAtomic` 把 `history.jsonl` 原子替换为空文件并重新打开 append 句柄，再清空内存消息表，从而保留崩溃安全与重启一致性。随后删除 `<下载目录>/.qingchat/parts/` 下已无主的分片；联系人、身份、配置、已完成下载文件与发送方原文件不动。
- 清理是本机操作：不发送协议通知，也不删除对端的历史。之后新到达的文字/文件消息按正常流程从头记录。

### 8.3 截图与标注

截图、框选、标注（矩形/椭圆/箭头/画笔/马赛克/文字）、剪贴板、另存 PNG、以及完成后发送给当前好友都只在客户端完成；发送复用了既有的文件消息与 QUIC 单向数据流，因此同样具备断点续传、SHA-256 完整性校验与自动/手动接收能力，不需要新增线上消息类型。

## 9. 消息撤回（`recall` / `recall_ack`）

撤回是协议版本 1 上新增的可选控制帧；`AppID`、`ALPN`、`Version` 均不变。旧版本遇到未知帧类型直接忽略，因此旧节点不会崩溃，但也不会执行撤回。

### 9.1 帧格式

```json
{"t":"recall","mid":"<原消息 ID>"}
{"t":"recall_ack","mid":"<原消息 ID>","ok":true}
```

`recall` 只由原发送方发给原接收方；`recall_ack` 沿同一 QUIC 控制流返回，`ok=false` 表示拒绝/失败。`mid` 必须通过 `validWireID`。

### 9.2 发送方状态与资格

`Service.RecallMessage(msgID)` 与 `Service.CanRecall(msgID)` 共用 `recallBlockReason`：

- 消息必须存在、未撤回、方向为 `out`；
- 对端当前必须有活跃连接（离线直接拒绝 `ErrRecallPeerOffline`）；
- 文字消息状态必须为 `delivered` 或 `read`；文件消息必须有 `File` 且状态为 `done`；
- 离线排队（`pending` / `waiting` / `offering` / 传输中 / 等待确认）、未完成文件、他人的消息均返回相应错误，不产生墓碑。

校验通过后先在内存 `recallPending[msgID] = {peerID, time}` 登记（不持久化），再向该连接发送 `recall`；连接断开时 `handlePeerDisconnected` 清理该对端的待确认项。发送方**不会**在本地先行删除，只有收到匹配的 `recall_ack(ok=true)` 后才执行本地墓碑化。

### 9.3 接收方处理

`handleRecall(pc, env)`：

1. 本地找不到该消息（例如已清空历史）：直接回 `recall_ack(ok=true)`，保证重发与丢确认场景幂等。
2. 消息存在但方向不是 `in` 或 `PeerID != pc.nodeID`：回 `ok=false`，不修改任何内容。
3. 消息已是墓碑：直接回 `ok=true`。
4. 文字消息：无论未读/已读均可撤回；文件消息要求 `File.Status == done`，否则 `ok=false`（避免破坏入站活动传输）。
5. 调用 `Store.RecallMessage(id)`：内存替换为墓碑；重写 `history.jsonl`；若为文件且 `SavedPath` 位于配置的下载目录内，尽力 `os.Remove` 该自动保存副本（发送方原文件不在本机路径中，不受影响）。失败只记 WARN，消息仍撤回。
6. 发出 `EventMessages` 并回 `recall_ack(ok=true)`。

### 9.4 墓碑、持久化与日志压缩

- `ChatMessage.Recalled = true`；保留 `ID / PeerID / SenderID / Direction / Kind / Timestamp` 以维持会话时间线，`Text` 清空、`File` 置为 `nil`、`Status` 清空、`Read = true`（撤回的未读消息不再计入未读数）。UI 为 `direction=out` 显示「你撤回了一条消息」，`in` 显示「对方撤回了一条消息」；会话列表预览为「撤回了一条消息」。
- `Store.RecallMessage` 在 `Store.mu` 下先更新内存消息，再调用 `rewriteHistoryLocked`：关闭 append 句柄，用 `writeAtomic` 把**当前全部消息快照**（含墓碑）原子写入 `history.jsonl`，随后重新打开 append 句柄。这样旧日志行中的原文、文件名、SHA-256 与本地路径都被彻底移除；写入失败时回滚内存并保留旧文件。
- 墓碑随历史持久化；重启后 `recoverPending`、`resumePendingForPeer`、`handleAck`、`handleReadReceipt`、`MarkRead`、`hasPendingForPeer` 都跳过 `Recalled` 消息，不会把墓碑误判为未送达/待发送，也不会被迟到的回执改写。
- `ClearHistory` 会连同墓碑一起清空；墓碑不可恢复为原文。

### 9.5 确认与异常路径

- 发送方 `handleRecallAck` 只处理在 `recallPending` 中且 `peerID == pc.nodeID` 的确认；未请求的、来自其他连接的或伪造的 `recall_ack` 一律忽略。`ok=false` 仅写 WARN、清除待确认项，本地消息保留。
- 若接收方已完成撤回但确认丢失：发送方本地保留原文，用户可再次右键撤回；接收方返回幂等 `ok=true`，发送方完成本地墓碑化。若发送方在收到确认前重启，待确认项丢失，本地保留原文，对端已是墓碑；用户重新发起撤回即可同步（或清空历史）。
- 该机制不改变文件传输状态机；活动传输期间不可撤回（文字离线队列同样不可撤回）。文件撤回后，接收方已保存副本被尽力删除；若删除失败（被占用/已移动）只保留文件并记日志，双方聊天记录与预览仍已撤回。

## 10. 双向消息通路验证（`ping` / `pong`）：“聊不通不互加”

为避免在单向可达、广播不对称或连接建后即断流的办公网环境里产生“能出现在列表里却永远聊不通”的好友，联系人写入与在线判定从“完成握手”收紧为“握手成功且实测双向消息可通”。协议版本 `Version` 与 ALPN 不变。

### 10.1 帧与流程

- 收到 `ping`（`mid` 必须是合法的 `validWireID`）时，立即在同一控制流回 `pong`，`mid` 原样带回。
- `registerConn` 接受连接并启动读写循环后，**不立即调用 `onPeerConnected`**，而是调用 `startPeerVerification`：
  1. 生成 16 字节随机 token（32 位 hex）存入 `pc.verifyToken`；
  2. 启动超时定时器，默认 `peerVerifyTimeout = 5s`；
  3. 发送 `{"t":"ping","mid":"<token>"}`。
- `handlePong` 校验：连接尚未 `verified`、`mid` 非空且等于 `pc.verifyToken`、且该连接仍是 `s.conns[nodeID]` 的当前连接；全部满足才置 `verified = true`、停止超时定时器并调用 `onPeerConnected`。

### 10.2 为什么收到匹配 `pong` 就代表双向可发消息

- 对端能回出匹配的 `pong`，说明本端发出的 `ping` **确实到达了对方控制流处理函数**（本端 → 对端方向通）；
- `pong` 能被本端收到，说明对方发出的应用层消息**确实回到了本端控制流处理函数**（对端 → 本端方向通）。
- 双方各自独立执行同一验证：本端主动发的 `ping` 验证一次，对端主动发的 `ping` 由本端回 `pong` 配合对端验证一次。双方都收到各自 token 的 `pong` 后，各自才在本地写入联系人，从而实现对称互加。

### 10.3 未通过验证的状态与超时清理

- **不进通讯录、不算在线**：`verified == false` 的连接不进入在线表、不触发 `onPeerConnected` 和 PEX 广播；`Peers()`、`onlineSet()`、`getConn()`（发文字/文件/撤回使用）、`buildPeerRecords`（PEX 在线记录来源）、`broadcastPeerList` 均只认 `verified == true` 的连接。因此验证中的连接在界面上完全不可见（对新好友），也不会被提前推荐给第三方。
- **超时处理**：定时器触发时与 `handlePong` 通过同一把 `verifyMu` 互斥串行化。若仍未 `verified`，先为该地址登记一次指数退避（`2s → 4s → … → 60s`，与拨号失败共用 `dialFails`/`dialNext`），再调用 `removeConn(pc)` 关闭连接；不会写入通讯录，也不会产生离线好友行。之后由正常拨号循环按退避间隔重试，重试过程中只要探针不过，依然不会落盘，也避免对异常节点造成每 5 秒一次的重连风暴。
- **并发保护**：`handlePong` 在持锁期间再次确认 `s.conns[pc.nodeID] == pc`，防止迟到的 `pong` 把已被超时定时器关闭的连接重新写入通讯录。
- **已有老联系人**：此前已验证过的好友不会因为一次重连验证超时被删除联系人或历史；重连验证通过前只显示离线，消息在本地 `pending` 排队，重连并验证通过后由 `resumePendingForPeer` 自动补发。

### 10.4 兼容性与行为边界

- **与旧版客户端**：旧版收到未知 `ping` 帧会直接忽略、不回复 `pong`。因此新版与不支持 `ping/pong` 的旧版之间**无法完成自动互加**（这符合“未实测双向消息可通就不互加”的原则）。需要互通的环境请统一升级到此版本。广播报文本身不含探针字段，格式未变。

### 10.5 内存在线邻居与持久好友分离（好友发现模型收敛）

为消除历史版本中“自动发现即写 `contacts.json`”带来的离线陌生人残留、删除复活和多层清理补丁，本版本将好友数据拆为两个来源，`Peers()` 在读取时合并：

1. **内存在线邻居表（不新增独立 map，直接由 `s.conns` 中 `verified == true` 的连接承载）**：
   - 任何通过双向验证的连接都会出现在 `Peers()` 中（`Online=true`，昵称/地址/公钥取当前连接实时值），不要求写入 `contacts.json`；
   - 连接断开从 `s.conns` 移除后，未落盘的邻居自动从 `Peers()` 消失（而不是留下一条离线记录）。
2. **持久好友表（`contacts.json`）**，只有满足下列任一条件才在 `onPeerConnected` 写入或保留：
   - 已存在于 `store.Contacts()`（存量好友原样保留，用户删除聊天记录后保留好友的承诺不变）；
   - 本地已有与该 `NodeID` 的聊天记录（`store.HasPeerMessages`）；
   - 对端地址匹配 `config.seeds` 中的非网段单地址种子（`isSeedAddress`）。
3. **聊天自动转正**：向未落盘的在线邻居发第一条文字/文件（`ensureContactForMessaging`），或收到对方第一条文字/文件（`handleText` / `handleFileOffer`），会立即把对方写入 `contacts.json` 成为持久好友；此后对方下线仍显示为离线持久好友。
4. **PEX 在线名单来源**：`buildPeerRecords` 直接从 `s.conns` 中 `verified == true` 的连接构造（而非从 `contacts.json` 过滤），保证未落盘的在线邻居也能被正常推荐给其他好友，同时离线持久好友绝不会被 PEX 广播。
5. **删除抑制与标记文件退役**：彻底移除 `deleted_contacts.json`、`store.SuppressContact` / `UnsuppressContact` / `ContactSuppressed` 及所有分支，也不再读写 `legacy_pex_cleanup_v1.done`。删除离线好友就是“删除持久联系人 + 删除会话历史 + 清理传输状态”，离线时任何线索都不会写回 `contacts.json`。启动清理收敛为单个幂等函数 `reconcilePersistedContacts`（每次启动执行、无标记文件）：仅删除自身 NodeID / 本机监听端点记录，以及（单实例模式 `PurgeLegacyGhostContacts=true` 下）指向本机 IP 的历史残留行，**绝不因联系人没有聊天记录而删除用户已有的持久好友**。
- **测试覆盖**：`verify_test.go` 覆盖探针失败不加好友与断流排队恢复；`presence_test.go` 覆盖未聊天邻居仅内存可见且下线消失、重启不复发、聊天自动双向转正落盘、手动种子未聊天也持久化等模型规则。
