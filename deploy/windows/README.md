# QQ堂怀旧版使用说明

> **本项目永久免费，请勿付费购买。** 公开获取地址：<https://github.com/kuuhaku1314/qqtang>

## 和朋友联机（最简单的方式）

到[发布页](https://github.com/Ykinya/qqtang/releases)下载，两种包任选一种，启动的都是修复了联机卡顿的服务端：

- `QQTang-Full.zip`：完整包，解压就能玩。见[完整包使用说明](https://github.com/Ykinya/qqtang/blob/main/deploy/easy-start/完整包使用说明.md)。
- `QQTang-Easy-Start.zip`：小包，第一次运行时自动下载 v1.3.4 游戏包。见[一键联机包使用说明](https://github.com/Ykinya/qqtang/blob/main/deploy/easy-start/使用说明.md)。

解压后：

- **房主**双击 `1-房主启动`，按提示选地址，把显示的“服务器地址”发给朋友。
- **玩家**双击 `2-玩家启动`，输入房主发来的地址。
- 不玩了，房主双击 `3-停止服务端`。
- 互相看不到行动或觉得卡：打一局后，房主双击 `4-联机检查`。公网开服必须同时转发 TCP 端口和 **UDP 18000**。

## 普通玩家

注：较旧的 Windows 或未安装运行库的 Windows Server 启动时，可能提示 `onnxruntime error` 或 DLL 初始化失败。请安装 [Microsoft Visual C++ x64 运行库](https://aka.ms/vc14/vc_redist.x64.exe)，安装完成后重新启动服务端。

1. 完整解压发布包，进入包含`QQTang-Launcher.exe`的目录，不要直接在压缩包内运行。
2. 双击`QQTang-Launcher.exe`。
3. 在“服务端”区域选择“仅本机”，点击“启动服务端”。
4. 在“游戏客户端”区域保持`127.0.0.1`，点击“启动一个客户端”。
5. 使用本地账号`1000001`、初始密码`123456`登录；请勿输入真实QQ密码。
6. 结束时分别点击“停止所有客户端”和“停止服务端”。

重复点击“启动一个客户端”即可多开，实例和本地测试账号会自动顺延；第二个默认账号为`1000002`，初始密码同为`123456`。启动器不设置固定客户端数量上限，房间人数仍服从地图限制。

## 玩法配置与AI模型

发布包中的配置可以直接编辑，保存后重启对应进程生效，无需重新编译服务端。

| 文件 | 用途 |
| --- | --- |
| `data/qqt_competitive_map_rules.json` | 全部326个竞技地图的ID、中文名称和变身道具开关 |
| `runtime/client-patched/config/avatarforge.ini` | 可锻造装扮名单和客户端锻造定义 |
| `data/qqt_forge_rules.json` | 水晶成功率、特效等级和颜色权重 |
| `configs/models/qqtang-rule1.onnx`及配套JSON | 普通竞技AI模型、接口和采样设置 |

地图变身开关默认开启，设为`false`时先过滤变身道具，再正常分配剩余道具。景阳岗、新年瑞兽及它们的道具场版本默认关闭。详见[地图配置](docs/competitive-map-rules.md)。

锻造名单覆盖当前目录的帽子、身体、糖泡及全部146种翅膀/背饰。客户端与服务端使用同一名单，修改后需同时重启两者，详见[锻造配置](docs/avatar-forge-rules.md)。

普通竞技的AI支持从全部295种特殊糖泡中随机选择装扮，并按配置搭配锻造颜色和1～5级特效，整局保持固定。默认配置的三个数组均为`[0]`，使用普通默认糖泡、无颜色、无特效。

可用服务端配置`competitive_ai`中的`bubble_costume_item_ids`、`bubble_costume_color_ids`、`bubble_costume_effect_levels`三个数组限定AI糖泡装扮、颜色和特效等级。数组缺省或为`[]`时该项不启用；数组中的0也参与随机，分别表示普通泡、无颜色、无特效。特效只在有颜色的特殊糖泡上应用。修改后重启服务端，详见[三个数组的用法](docs/avatar-forge-rules.md)及[全部295种糖泡的ID与名称](docs/ai-bubble-costumes.md)。

当前随包模型为**U2392**，采用卷积网络和256维GRU记忆，输入117个空间通道、187个标量，输出45个联合动作；采样使用MinP0.1、温度1。模型、配套元数据和运行库须保持匹配，详见[模型文件](configs/models/README.md)和[ONNX网络架构](docs/onnx-network-architecture.md)。

## TP 已完全移除

发布版 `Client.exe` 已重建为普通 PE 启动链，不再启动或依赖旧版腾讯 TP。原版 `ClientBase.dll`、`TerSafe.dll`、`TenSLX.dll`、`TP3Helper.exe` 与 `TesSafe.sys` 均未随包分发。包内同名 `TerSafe.dll` 是本项目生成的 2 KB 无保护协议 ABI 兼容层，只补齐老客户端模块之间仍会调用的对象和数据变换接口；它不含原版 TP 代码，不进行安全扫描，也不会启动保护服务。运行时不会安装、注册或加载 TP 内核驱动。

## 无界面服务端脚本

完整发布包现在同时提供：

- `start-server-windows.cmd`：Windows AMD64
- `start-server-linux-amd64.sh`：Linux AMD64 / x86_64
- `start-server-linux-arm64.sh`：Linux ARM64 / aarch64

Linux 使用示例：

```sh
chmod +x start-server-linux-*.sh
./start-server-linux-amd64.sh
```

ARM64 主机运行 `./start-server-linux-arm64.sh`。三个脚本都会在前台运行，按 `Ctrl+C` 停止；也支持由 systemd、Docker 等通过 `SIGTERM` 托管。

脚本读取 `configs/network.json`：`local` 只监听本机，`lan-host` 用于局域网主机，`remote-host` 用于公网服务器。公网模式的 `server_ip` 与 `client_server_ip` 可填写玩家可访问的真实 IPv4 或域名；域名会解析为 IPv4 A 记录后写入客户端配置及原生目录协议。Linux 服务端仍需要完整发布包中的 `configs`、`data` 与 `runtime/client-patched` 静态配置，不能只复制服务端二进制。AMD64 与 ARM64 启动脚本会分别加载包内对应架构的 ONNX Runtime `.so`。

公网或局域网主机需自行放行 TCP `17000/18000/18001/18080/18443` 和 UDP `18000`。脚本不会自动修改防火墙、提权或关闭安全功能。

## 存档、GM 与日志

- 存档：`runtime/data/qqtang.sqlite`，升级或迁移前请自行备份。
- GM：默认 `http://127.0.0.1:18100/gm/`；远程开放前必须设置强密码。
- 服务端日志：`runtime/logs/server-local.jsonl`，图形启动还会写入 `local-server.stdout.log` 与 `local-server.stderr.log`。
- 客户端日志：`runtime/logs/local-client-launch*.json` 与 `local-launcher*.stderr.log`。

不要关闭 Windows Defender、防火墙，也不要从第三方 DLL 网站下载系统文件。

远程 GM 的控制台配置方式：先在 `configs/network.json` 中将 `gm_remote` 设为 `true`，然后首次启动时把密码从标准输入传给服务端（密码不会出现在命令行或明文配置中）：

```sh
read -r -s -p 'GM password: ' QQTANG_GM_PASSWORD; echo
printf '%s\n' "$QQTANG_GM_PASSWORD" | ./start-server-linux-amd64.sh -gm-username admin -gm-password-stdin
unset QQTANG_GM_PASSWORD
```

ARM64 替换启动脚本名。Windows PowerShell 可使用：

```powershell
$credential = Get-Credential -UserName admin
$credential.GetNetworkCredential().Password | .\start-server-windows.cmd -gm-username $credential.UserName -gm-password-stdin
```

凭据保存为 `configs/gm-auth.json` 中的 PBKDF2 加盐校验值；后续直接运行启动脚本即可。
