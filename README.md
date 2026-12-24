# GoBlog

一个轻量的个人博客系统：**单个二进制文件**，内置 **SQLite** 数据库，后台用**邮箱验证码**登录。
不用另外安装数据库或任何运行环境，支持 **x64（amd64）** 和 **arm64**，专为 Alpine Linux 静态编译。

## 功能

- **所见即所得编辑器**（也可一键切到 Markdown 源码），正文始终以 Markdown 保存；图片和**任意文件**可以点按钮上传、直接粘贴或拖进编辑框
- 代码块显示语言，文章页和编辑器里都能**一键复制代码**
- **文章历史记录**：每次保存自动留下一个版本，可以对比改了什么、预览旧版本、一键恢复（恢复错了也能再恢复回来）
- **附件管理**：列表、按类型筛选、搜索、**秒传（SHA-256 识别重复文件）**、**全屏预览图片**、**多选 / 全选批量删除**、查看被几篇文章引用、复制完整链接、复制 Markdown、下载、删除；常见文件类型（PDF、Word、Excel、PPT、压缩包、音视频、代码、电子书、安装包、字体等）都有专门的图标
- **从附件库插入**：写文章时可以从已上传的附件里挑选（搜索、按类型筛选、多选），按选择顺序插入
- **简洁的文章列表**：首页、分类、标签、搜索结果只列标题（加日期、分类、标签等小字），不再显示正文摘要
- **发布时间和编辑时间**：文章页、首页列表、后台列表、导出的 PDF 都会显示；只有文章发布后改过标题、正文、标签或分类才会显示“编辑于”，原样保存或草稿阶段的修改不算
- **点头像登录**：左上角头像就是登录入口，登录后回到原来的页面
- **导出 PDF**：勾选文章点一下就直接下载 PDF（程序自带中文字体，服务器上不用装任何东西）：封面、带页码的目录、书签、页眉页脚，文字可复制、链接可点击
- **容器运行**：GitHub 自动编译 amd64 / arm64 镜像推到 ghcr.io，Podman / Docker 一条命令启动，第一次用环境变量自动生成配置
- **备份与恢复**：后台独立的「备份」页面：立即备份（完整或仅数据库，存到服务器或直接下载）、每天 / 每周定时自动备份并只保留最近几份、服务器上的备份一键下载 / 恢复 / 删除、上传电脑上的备份文件恢复；恢复前自动保存当前数据库，恢复错了能退回去；命令行 `goblog backup` / `goblog restore`
- **评论**：访客填昵称就能评论（邮箱、网址可选），支持回复（楼中楼）、博主标记；默认审核后显示，也可以设为直接显示或关闭，单篇文章可单独关闭；新评论邮件通知博主；“写作台 → 评论”里审核、标为垃圾、删除、直接回复，支持批量操作；自带防刷（隐藏字段、提交时间检查、同一 IP 限频、重复内容拦截），不依赖任何第三方服务
- **自定义代码**：“站点设置 → 自定义代码”里填 CSS 和 JavaScript，加到前台所有页面；可以直接粘贴统计代码（百度统计、Google Analytics、Umami 等），外部脚本的域名自动放行。写作台和登录页不加载，写错了也不影响后台
- **批量管理**：在“全部内容”里勾选多篇（可全选，按住 Shift 连选），底部弹出操作栏：移动到分类、改为已发布 / 草稿 / 公开 / 非公开、导出 PDF、删除（进回收站，可撤销）；回收站里也能批量恢复、彻底删除
- **RSS 订阅**：顶部栏的 RSS 图标，地址是 `/feed.xml`
- **非公开文章**：编辑时勾选“非公开”，文章只有登录后才能看到；访客打开链接只会看到“需要登录”，首页、归档、标签、分类、搜索、RSS、站点地图里都没有它，只被它引用的附件访客也打不开
- **回收站**：删除的文章和附件先进回收站，删除后可以一键“撤销”，30 天内（可配置）随时恢复，过期自动彻底删除；附件放进回收站后链接暂时失效，恢复后原链接继续可用
- **命令行管理附件**：`goblog files` 查看、`goblog files delete` 删除、`goblog files prune` 清理没用的附件、`goblog trash` 管理回收站；打开着的附件页面会**实时更新**
- **文章分类**：新建、改名、删除分类（名称不能重复）；首页按分类筛选，有单独的分类页
- **草稿自动保存**：写作时内容随时存一份在浏览器里，登录过期、断网、误关页面后再打开编辑页会自动恢复；保存成功或退出登录后自动删除，临时登录时关掉标签页就没了
- **同时编辑提醒**：同一篇文章在别处（另一台设备、另一个标签页）保存过之后，再保存旧页面会先提示，列出两边的不同，由你决定用哪一份，不会悄悄覆盖
- 草稿、独立页面（如“关于”）、标签、归档、搜索、分页、RSS、Sitemap
- **自定义头像**：在后台上传，显示在左上角（和站名、一句话介绍在一起）和浏览器标签页上
- **邮箱验证码登录**：只有配置文件白名单里的邮箱能收到验证码，没有密码可被猜
- **通行密钥登录**：在“登录设备”页添加后，用指纹、面容或锁屏密码就能登录，不用等邮件；邮箱验证码仍然可用
- **在已登录的设备上看验证码**：在新设备上登录时，其他保持登录的设备只要开着写作台，右下角会实时显示验证码和请求它的设备、IP，不用打开邮箱；用掉或过期后自动消失。临时登录的设备不显示。验证码明文只留在内存里
- **登录设备管理**：查看在哪些设备上登录过（浏览器、系统、IP、最近活动），可以单独让某台设备退出（退出登录前都会再确认一次）
- **登录保持 7 天、自动续期**：默认 7 天有效（`session_days` 可改），期间只要访问过网站就自动顺延，连续 7 天不用才需要重新登录
- **临时登录**：登录时勾选，关闭浏览器后自动退出，适合在别人的电脑上用
- **简短的文章链接**：文章和页面的地址是数字 ID，如 `/post/12`，复制分享不会变成一长串编码；以前的 `/post/标题` 旧链接会自动跳转过来
- 命令行管理：`./goblog start | stop | restart | reload | status`
- 一个配置文件 `goblog.conf` 管理端口、发信服务器、白名单等
- **SMTP 密码自动加密**：配置文件里填明文即可，首次运行自动加密成 `enc:v1:...`
- 现代应用风界面：白卡片、亮蓝主色、圆角按钮，顶栏一键切换深色/浅色；登录页 6 格验证码，输满自动登录；删除等操作用确认弹窗
- 安全：验证码只存哈希、一次有效、限时；同一来源 60 秒只能发一次；同一 IP 输错 5 次锁 10 分钟；验证码只在请求它的浏览器里有效，别人反复请求或输错不会影响你，登录过的设备也不受别人刷次数的影响；不暴露白名单；SMTP 强制加密；CSRF 防护；Markdown 防 XSS
- 以 root 启动时可自动切换到普通用户运行
- 数据在 SQLite（`blog.db`）里，后台一键下载完整备份

---

## 一、上传到 GitHub 自动编译

1. 在 GitHub 新建一个仓库（公开或私有都可以）。
2. 把本项目所有文件上传进去（**注意要包含 `.github` 这个隐藏目录**）：
   ```sh
   cd goblog
   git init
   git add .
   git commit -m "初始化"
   git branch -M main
   git remote add origin https://github.com/你的用户名/goblog.git
   git push -u origin main
   ```
3. 打开仓库的 **Actions** 页面，就能看到“编译”任务在运行，几分钟后完成。除了下面的二进制文件，还会推送容器镜像（见“二、用容器运行”）。

> 编译时 GitHub 会自动下载 SQLite 驱动，你本地不需要装 Go。

**下载编译好的文件**

- **正式发布（推荐）**：打一个 `v` 开头的标签，编译完成后 **Releases** 页面会出现下载文件：
  ```sh
  git tag v1.0.0
  git push origin v1.0.0
  ```
  | 文件 | 适用 |
  | --- | --- |
  | `goblog-linux-x64.tar.gz` | 普通 x86_64 服务器 / VPS |
  | `goblog-linux-arm64.tar.gz` | ARM 服务器（甲骨文 ARM、树莓派 64 位等） |
- **临时下载**：每次推送后，在 Actions 那次运行的详情页底部 **Artifacts** 里下载（需登录 GitHub）。

> 不确定服务器架构？执行 `uname -m`：`x86_64` 用 x64，`aarch64` 用 arm64。

---

## 二、用容器运行（Podman / Docker）

推送到 GitHub 后，Actions 里的“容器镜像”任务会编译 **amd64 和 arm64** 两个架构的镜像，推送到 GitHub 自带的镜像仓库：

```
ghcr.io/你的用户名/goblog
```

| 标签 | 什么时候更新 |
| --- | --- |
| `latest` | main 分支每次推送，以及每次打 `v` 开头的标签发布新版本时 |
| `1.2.3`、`1.2` | 打 `v1.2.3` 这样的标签时 |
| `sha-1a2b3c4` | 每次推送（对应那次提交，想回退到某个版本时用） |

> 第一次推送后，镜像默认是**私有**的。要么在 GitHub 个人主页 → **Packages** → goblog → **Package settings** → **Change visibility** 改成 Public；
> 要么在服务器上先登录：`podman login ghcr.io -u 你的用户名`，密码填一个勾选了 `read:packages` 权限的 Personal Access Token。

镜像基于 Alpine，里面只有一个静态编译的程序和发信用的根证书。容器里以 root 运行：rootless Podman 下它就是宿主机上执行 podman 的那个普通用户，
挂载目录里的文件在宿主机上也归这个用户，可以直接编辑配置、拷贝备份，不会有权限问题。

### 第一次运行

数据全部放在挂载的目录里（下面用 `/mnt/goblog`）。第一次启动时程序用环境变量自动生成配置文件 `goblog.conf`，并把 SMTP 密码加密保存：

```sh
mkdir -p /mnt/goblog
podman run -d --name goblog --restart=always \
  --network host \
  -v /mnt/goblog:/data \
  -e GOBLOG_HOST=127.0.0.1 -e GOBLOG_PORT=8080 \
  -e GOBLOG_ADMIN_EMAILS=you@example.com \
  -e GOBLOG_SMTP_HOST=smtp.qq.com -e GOBLOG_SMTP_PORT=587 \
  -e GOBLOG_SMTP_USERNAME=blog@qq.com \
  -e GOBLOG_SMTP_PASSWORD='邮箱授权码' \
  ghcr.io/你的用户名/goblog:latest

podman logs -f goblog          # 看启动日志
```

用的是 host 网络（和 Caddy 一样），只监听本机的 127.0.0.1:8080，外网连不上，由 Caddy 反向代理：

```
blog.example.com {
    reverse_proxy 127.0.0.1:8080
}
```

这样 Caddy 是从本机访问的，访客真实 IP 不需要额外设置。然后到后台“站点设置”把站点地址填成 `https://blog.example.com`。

**环境变量只在第一次（目录里还没有 goblog.conf 时）用来生成配置文件**，之后以配置文件为准。要改设置就编辑 `/mnt/goblog/goblog.conf`，
再 `podman restart goblog`。配置文件生成后，SMTP 密码已经加密保存在里面，建议把容器重建一次、去掉 `GOBLOG_SMTP_PASSWORD`，
免得明文密码留在 `podman inspect` 里：

```sh
podman rm -f goblog
podman run -d --name goblog --restart=always --network host -v /mnt/goblog:/data ghcr.io/你的用户名/goblog:latest
```

| 环境变量 | 对应配置 | 说明 |
| --- | --- | --- |
| `GOBLOG_ADMIN_EMAILS` | `[login] allowed_emails` | 能登录后台的邮箱，多个用逗号分隔（必填） |
| `GOBLOG_SMTP_HOST` | `[smtp] host` | 发信服务器（必填） |
| `GOBLOG_SMTP_PORT` | `[smtp] port` | 587（STARTTLS）或 465（SSL），默认 587 |
| `GOBLOG_SMTP_USERNAME` | `[smtp] username` | SMTP 账号 |
| `GOBLOG_SMTP_PASSWORD` | `[smtp] password` | SMTP 密码或授权码（必填，写入后立即加密） |
| `GOBLOG_SMTP_FROM` | `[smtp] from` | 发信邮箱，默认同账号 |
| `GOBLOG_SMTP_FROM_NAME` | `[smtp] from_name` | 发件人名称，默认用站点标题 |
| `GOBLOG_HOST` / `GOBLOG_PORT` | `[server] host` / `port` | 监听地址和端口，默认所有网卡的 8080 |
| `GOBLOG_TRUST_PROXY` | `[server] trust_proxy` | 见下面“不用 host 网络” |
| `GOBLOG_TIMEZONE` 或 `TZ` | `[server] timezone` | 默认 Asia/Shanghai |

必填的三项没给全时，程序只生成配置文件就退出，并在日志里提示：编辑 `/mnt/goblog/goblog.conf` 填好后 `podman start goblog` 即可。

**不用 host 网络**的话，把端口只映射到本机，并信任所有来源（反正只有本机的 Caddy 能连到这个端口；rootless Podman 转发端口时，容器看到的来源地址不一定是 127.0.0.1）：

```sh
podman run -d --name goblog --restart=always -p 127.0.0.1:8080:8080 -v /mnt/goblog:/data \
  -e GOBLOG_TRUST_PROXY=true -e GOBLOG_ADMIN_EMAILS=... -e GOBLOG_SMTP_HOST=... -e GOBLOG_SMTP_PASSWORD=... \
  ghcr.io/你的用户名/goblog:latest
```

### 日常操作

```sh
podman logs -f goblog                                   # 日志（登录、错误、自动备份都在这里）
podman exec goblog goblog test-mail you@example.com     # 测试发信
podman exec goblog goblog reload                        # 改了 [smtp] / [login] 后重新加载，不中断
podman restart goblog                                   # 改了其他配置后重启
podman exec goblog goblog backup /data/full.tar.gz     # 命令行备份到 /mnt/goblog/full.tar.gz（后台“备份”页面也能做）
podman exec -it goblog goblog restore /data/xxx.tar.gz  # 命令行恢复
podman exec goblog goblog files list                    # 其他命令同理：files、trash……
```

镜像自带健康检查（每 30 秒访问一次 `/healthz`），`podman ps` 里能看到 `healthy`。

**升级**：拉取新镜像，用同样的参数重建容器，数据都在 `/mnt/goblog` 里不受影响：

```sh
podman pull ghcr.io/你的用户名/goblog:latest
podman rm -f goblog
podman run -d --name goblog --restart=always --network host -v /mnt/goblog:/data ghcr.io/你的用户名/goblog:latest
```

**开机自启**：rootless Podman 的 `--restart=always` 只管容器意外退出后的重启；系统重启后，用你启动其他容器的方式把它也启动起来即可（`podman start goblog`）。

### 从二进制版搬到容器

1. 在原来的博客后台“备份”页面点“直接下载”一份**完整备份**（或者 `goblog backup full.tar.gz`），然后停掉旧服务：
   `rc-service goblog stop && rc-update del goblog`。
2. 按上面的方法启动容器，用白名单邮箱登录后台。
3. 后台“备份”页面 → “从文件恢复”，选第 1 步的备份文件。文章、分类、附件、站点设置（含头像、自定义代码）都会恢复。
   也可以把备份文件放进 `/mnt/goblog`，执行 `podman exec -it goblog goblog restore /data/full.tar.gz -y`。

旧的 `goblog.conf` 不用搬：容器会用环境变量生成新的，SMTP 密码用新的密钥重新加密。

`/mnt/goblog` 里的文件：`goblog.conf`（配置）、`secret.key`（加密 SMTP 密码的密钥，不要外传）、`blog.db*`（数据库）、`uploads/`（附件）、
`trash/`（回收站）、`backups/`（服务器上的备份）。**整个目录**就是博客的全部数据。

### 自己编译镜像

```sh
podman build -t goblog .                 # 在项目目录里
podman build --build-arg VERSION=v1.2.3 -t goblog:v1.2.3 .
```

---

## 三、快速开始

```sh
tar -xzf goblog-linux-x64.tar.gz
./goblog start          # 第一次运行会在程序旁边生成 goblog.conf，然后退出
vi goblog.conf          # 填写 SMTP 发信服务器和邮箱白名单（见下一节）
./goblog test-mail 你的邮箱@example.com    # 测试能否收到邮件
./goblog start          # 正式启动（后台运行）
```

然后浏览器打开 `http://服务器IP:8080/login`，输入白名单里的邮箱 → 收验证码 → 登录后台。

> 页面上没有显眼的“登录”按钮：**点左上角的头像**就能进入登录页，登录后会回到刚才看的页面；已登录时点头像进入写作台。也可以直接访问 `/login`。

### 命令一览

| 命令 | 作用 |
| --- | --- |
| `./goblog start` | 后台启动 |
| `./goblog stop` | 停止 |
| `./goblog restart` | 重启（改了配置文件后执行） |
| `./goblog reload` | 只重新加载 `[smtp]` 和 `[login]`（比如加白名单邮箱），不中断网站 |
| `./goblog status` | 查看是否在运行、PID、地址、健康检查 |
| `./goblog run` | 在前台运行（给 systemd / OpenRC / Docker 用，Ctrl+C 停止） |
| `./goblog init` | 生成配置文件模板 |
| `./goblog test-mail 邮箱` | 发一封测试邮件，检查 SMTP 配置 |
| `./goblog backup [文件路径]` | 备份数据库和附件为 `.tar.gz`（`--db-only` 只备份数据库），运行中也能安全执行 |
| `./goblog restore 备份文件` | 从备份恢复（`.tar.gz` 或 `.db`），运行中也可以执行；`-y` 跳过确认 |
| `./goblog files` | 列出所有附件（ID、类型、大小、引用数、文件名、地址） |
| `./goblog files list 关键词` | 按文件名筛选附件 |
| `./goblog files delete ID或地址...` | 把附件移到回收站，例如 `files delete 12 15` 或 `files delete /uploads/2026/11/xxx.pdf`；加 `--permanent` 直接彻底删除 |
| `./goblog files prune` | 把所有没有被文章引用的附件移到回收站 |
| `./goblog trash` | 查看回收站（文章编号 p 开头，附件编号 f 开头） |
| `./goblog trash restore p12 f5` | 从回收站恢复 |
| `./goblog trash delete p12` / `trash empty` | 彻底删除指定内容 / 清空回收站 |
| `./goblog files sync` | 重新整理附件列表（手动往 uploads 目录放了文件时用） |
| `./goblog version` / `help` | 版本号 / 帮助 |

所有命令都可以加 `-c 配置文件路径` 指定配置文件。不加时按这个顺序查找 `goblog.conf`：
环境变量 `GOBLOG_CONFIG` → 当前目录 → 程序所在目录 → `/etc/goblog/`。

---

## 四、配置文件 goblog.conf

```ini
[server]
port = 8080                 # 网站端口
host =                      # 留空=所有网卡；放在 Nginx/Caddy 后面填 127.0.0.1
data_dir = ./data           # 数据目录（数据库、图片、日志、PID），相对路径以配置文件所在目录为准
log_file =                  # 留空=数据目录/goblog.log
pid_file =                  # 留空=数据目录/goblog.pid
user =                      # 以 root 启动时切换到这个用户运行，例如 goblog；留空不切换
trust_proxy = auto          # 识别反向代理转发的访客真实 IP，见下文“绑定域名”
timezone = Asia/Shanghai
max_upload_mb = 100         # 单个附件大小上限（MB）
trash_days = 30             # 回收站保留天数，过期自动彻底删除；0 = 一直保留

[smtp]
host = smtp.example.com     # 发信服务器
port = 587                  # 587 = STARTTLS；465 = SSL
username = blog@example.com # SMTP 账号
password =                  # SMTP 密码 / 授权码，填明文即可，首次运行会自动加密
from = blog@example.com     # 发信邮箱（一般和账号相同）
from_name =                 # 发件人名称，留空用站点标题

[login]
allowed_emails = you@example.com, other@example.com   # 白名单，英文逗号分隔
code_ttl_minutes = 10       # 验证码有效期
session_days = 7            # 登录保持天数：期间有访问就自动续期（滑动过期）
```

> 上面为了说明在行尾写了注释，**实际配置文件里值的后面不能写注释**（因为密码里可能有 `#`）。
> 注释要单独占一行，以 `#` 开头。

**几点说明**

- **SMTP 密码**：QQ 邮箱、Gmail 等一般要在邮箱设置里开启 SMTP，并使用生成的“授权码 / 应用专用密码”，不是邮箱登录密码。
- **密码加密**：`password` 直接填明文。程序第一次运行（执行任何命令）时，会在数据目录生成密钥文件 `secret.key`（权限 600），
  用 AES-256-GCM 把密码加密，并把这一行改写成 `password = enc:v1:...`，配置文件其余内容和注释保持不变。
  以后要**换密码**，把整行改回明文 `password = 新密码`，再执行 `reload` 或 `restart`，会自动重新加密。
  - 这样配置文件被复制、截图、误传到网上时不会泄露密码；但能读取服务器上 `secret.key` 的人仍然可以解密，所以 **`secret.key` 不要外传**。
  - 如果 `secret.key` 丢了（比如换了服务器没带上），启动时会提示，把 password 改回明文即可。
- **安全**：程序只会通过加密连接发信。587 端口要求服务器支持 STARTTLS，不支持时拒绝发送，不会明文传密码。
- **白名单**：不区分大小写。不在白名单的邮箱请求验证码时，页面提示和白名单内的一样（防止被人探测哪些邮箱能登录），但不会真的发信，日志里会记一笔。发信在后台进行，页面不会等；**一直收不到验证码时，发信失败的原因在日志里**，也可以用 `goblog test-mail` 试发。
- **配置文件权限**：自动生成时是 `600`（只有自己能读），因为里面有 SMTP 密码。
- 修改 `[smtp]` / `[login]` 后执行 `./goblog reload` 即可生效；从白名单删掉的邮箱，已登录的会话会立刻失效。
  修改 `[server]` 需要 `./goblog restart`。

---

## 五、在 Alpine 上安装为系统服务（开机自启）

把 `goblog` 和本项目的 `deploy/` 目录传到服务器，然后：

```sh
cp goblog deploy/
cd deploy
sh install.sh
```

它会：安装程序到 `/usr/local/bin/goblog`、创建 `goblog` 系统用户、生成 `/etc/goblog/goblog.conf`（数据放 `/var/lib/goblog`，以 goblog 用户运行）、设置开机自启。
然后按提示编辑配置并启动：

```sh
vi /etc/goblog/goblog.conf
goblog -c /etc/goblog/goblog.conf test-mail 你的邮箱
rc-service goblog start
```

之后用 `rc-service goblog start|stop|restart|reload|status` 或 `goblog -c /etc/goblog/goblog.conf 命令` 都可以，两者效果相同。

### 绑定域名 + HTTPS（可选）

用 Caddy 最简单，会自动申请证书：

```sh
apk add caddy
cat > /etc/caddy/Caddyfile <<'EOF'
blog.example.com {
    reverse_proxy 127.0.0.1:8080
}
EOF
rc-update add caddy && rc-service caddy start
```

然后在 goblog.conf 里设置 `host = 127.0.0.1`（不让外网直接访问 8080 端口），执行 restart；
再到后台“站点设置”把站点地址填成 `https://blog.example.com`（RSS 和“复制链接”会用它）。

**访客真实 IP**：Caddy、Nginx 会把访客 IP 放在 `X-Forwarded-For` 请求头里转发过来。GoBlog 默认信任来自本机（127.0.0.1）和内网（Docker 等）的反向代理，
登录设备、日志、登录限速里看到的就是访客的真实 IP，不需要额外设置。对应 `goblog.conf` 里的 `trust_proxy`：

| 值 | 含义 |
| --- | --- |
| `auto`（默认） | 信任本机和内网地址的反向代理 |
| `false` | 只信任本机的反向代理（Caddy 和 GoBlog 在同一台机器时就够了） |
| `true` | 信任所有来源。只有在访客确实无法直连 GoBlog 端口时才用 |

> 只会从受信任代理的请求里取 `X-Forwarded-For`，并且从右往左跳过代理自己的地址，访客自己伪造这个请求头没有用。
> 已登录的设备会在下次访问时（5 分钟内）更新成真实 IP。

Nginx 的话：

```nginx
server {
    listen 80;
    server_name blog.example.com;
    client_max_body_size 110m;   # 要比 goblog.conf 里的 max_upload_mb 稍大
    proxy_buffering off;         # 附件页的实时更新需要
    proxy_read_timeout 1h;
    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

---

### 通行密钥登录

1. 先用邮箱验证码登录，打开写作台的“登录设备”页，点“添加通行密钥”，按浏览器提示用指纹、面容或锁屏密码确认。
2. 下次在登录页点“用通行密钥登录”即可。勾选“临时登录”对它同样有效。

- **必须用 https 的域名访问**（本机调试的 `http://localhost` 除外），用 IP 地址访问时不能使用，这是浏览器的规定。
- 通行密钥绑定添加时的域名，**换域名后需要重新添加**。
- 保存在 iCloud 钥匙串、Google 密码管理工具、1Password 等里面的会同步到你的其他设备；也可以用手机扫码在电脑上登录。
- 每次添加都会发一封邮件告知。不是你加的话，马上在“登录设备”页删除它，并退出其他所有设备。
- 设备丢了：用邮箱验证码登录，删除对应的通行密钥，再把那台设备退出登录。
- 服务器只保存公钥。恢复备份不会改动现有的通行密钥，所以迁移到新服务器后要重新添加。
- 邮箱从白名单删掉后，它的通行密钥也不能再登录。

## 六、写作与编辑器

编辑器分三块：

- **顶栏**：标题、分类、标签（逗号分隔）、🔒 非公开开关、实时字数，右边是「可视化 | Markdown」切换按钮（`Ctrl+/` 也能切换，选择会被记住）、全屏写作（Esc 退出）和“更多设置”（文章链接、发布时间、允许评论、作为独立页面）。
- **工具栏**：上传文件、从附件库插入、链接、标题（正文 / 标题 1–4）、撤销 / 重做、粗体、斜体、删除线、行内代码、无序 / 待办 / 有序列表、引用、代码块 + 语言选择、分割线、表格。
- **正文**：默认是可视化编辑，看到的就是发布后的样子；点顶栏的「Markdown」可以切到 Markdown 源码模式（纯文本，不渲染），选择会被记住。两种模式写的东西一样，保存的都是 Markdown，导出 PDF、RSS 和旧文章都不受影响。

可视化模式里也可以直接用 Markdown 的写法，在段落开头输入：

| 输入 | 效果 |
| --- | --- |
| `# ` ～ `###### ` | 标题 |
| `- ` / `1. ` | 无序 / 有序列表 |
| `[ ] ` / `[x] ` | 待办（点左边的方框勾选） |
| `> ` | 引用 |
| ` ```go ` 回车 | Go 代码块（语言可省略） |
| `---` 回车 | 分割线 |
| `\| 列1 \| 列2 \|` 回车 | 表格 |

常用快捷键：`Ctrl+S` 保存、`Ctrl+B / I` 粗体 / 斜体、`Ctrl+E` 行内代码、`Ctrl+K` 链接、`Ctrl+Z / Y` 撤销 / 重做、`Ctrl+0～4` 正文 / 标题 1～4、`Ctrl+/` 切换可视化和 Markdown 源码、`Shift+回车` 段内换行。代码块里回车自动保持缩进，`Tab` / `Shift+Tab` 缩进，末尾连续两个空行再回车（或 `Ctrl+回车`、`↓`）跳出代码块；表格里 `Tab` 跳到下一格，最后一格再按会新增一行；列表里 `Tab` / `Shift+Tab` 调整层级。

从网页、Word 等复制过来的内容会自动清理，只保留能用 Markdown 表达的格式（标题、粗体、斜体、链接、列表、表格、代码等）；粘贴多行纯文本时按 Markdown 排版。

### 历史记录

编辑页底部的“历史记录”列出这篇文章的每个版本。标题、正文或标签有变化时，每次保存都会留下一个版本；原样保存、只改分类或公开状态不会产生新版本。

- **和当前对比**：红色是旧版本里有、现在没有的，绿色是后来加上的，行内改动的字会加深标出。还可以看“这次改了什么”（和上一版对比）、预览排版效果和 Markdown 源码。
- **恢复到这个版本**：标题、正文、标签变回旧版本；分类、发布时间、草稿 / 非公开状态保持不变。恢复也会记成一个新版本，恢复前的内容仍然在列表里。
- 每篇保留最近 100 个版本，更旧的自动删除。旧版本里写过密码等敏感内容的话，可以点“清除旧版本”，只留当前内容。
- 升级前写的文章没有以前的历史，升级后第一次修改保存时，会把修改前的内容一起存下来。
- 历史记录只有登录后能看，包含在备份里；彻底删除文章时一起删除。
- 只在历史版本里用到的附件，附件页标为“仅历史版本在用”，`goblog files prune` 不会清理它们。

### 复制代码

每个代码块顶部显示语言，右上角有“复制代码”按钮，文章页和编辑器里都有。没有 HTTPS 的站点也能复制（自动退回到兼容方式）。

> 小提示：列表换一种符号（`-` 换成 `*`，或 `1.` 换成 `1)`）就是另一个新列表，这和 CommonMark 的规则一致。

---

## 七、附件

- 写文章时点“上传并插入”，或者直接把文件拖进 / 粘贴到编辑框：图片插入为图片，其他文件插入为带图标的下载卡片。
- 已经上传过的文件，点“从附件库插入”挑选即可：可以搜索文件名、按类型筛选，点选多个后按选择顺序插入到光标处（双击某个文件直接插入）。
- “写作台 → 附件”可以集中管理所有上传的文件，也可以在那里直接上传（支持拖拽、多选）。
- 每个附件都有“复制链接”，复制出带域名的完整地址（如 `https://blog.example.com/uploads/2026/11/xxx.pdf`），可以直接发给别人。域名取自“站点设置”里的站点地址；没填时用当前访问的地址。
- 单个文件默认最大 100 MB，在 goblog.conf 的 `[server] max_upload_mb` 修改。
- **安全**：只有图片、音视频、PDF、纯文本会在浏览器里直接打开；HTML、SVG、脚本等其他类型一律作为下载，并加了沙箱限制，防止上传的网页在本站执行脚本。下载时文件名保持上传时的原名（中文也可以）。
- 删除前会提示有几篇文章在引用它。删除的附件进入回收站，这期间文章里的链接 / 图片暂时打不开，恢复后原链接继续可用。
- **公开 / 非公开**：每个附件可以单独“设为非公开”（附件页每行的按钮，或者多选后在底部操作条里批量设置）。非公开的附件访客打不开：直接打开链接会提示登录，登录后自动回到这个文件；嵌在文章里的图片、下载链接对访客不显示。只被非公开文章或草稿用到的附件，即使没有手动设置，访客也一样打不开（标着“随文章非公开”）。如果把公开文章正在用的附件设为非公开，会先提醒一下。命令行：`goblog files private 12 15` / `goblog files public 12`。
- **秒传**：上传前浏览器会先算文件的 SHA-256，问一下服务器有没有一模一样的文件。已经有了就不再上传，直接用已有的附件并提示“已经上传过，秒传完成”（文件名不同也能认出来）；如果那个文件在回收站里，会顺便把它恢复。没走秒传的上传，服务器收完后也会再比对一次，同样的内容只存一份。旧版本上传的文件会在启动时于后台补算哈希。
- **全屏预览图片**：点图片的缩略图或文件名，在当前页面全屏查看，不再打开新标签页。← → 切换（只在当前筛选结果里切换），点图片或按空格在“适合屏幕 / 原始大小”之间切换，放大后可以拖动；手机上左右滑动切换、双击放大；Esc 关闭。按住 Ctrl/⌘ 点击仍然在新标签页打开。
- **批量操作**：每行前面有勾选框，表头可以全选（只选当前筛选出来的），按住 Shift 可以连选一段，Ctrl+A 全选，Esc 取消。选中后底部出现操作条：批量复制链接（每行一个）、批量复制 Markdown、批量删除（移到回收站，提示条里可以一键撤销）。

命令行删除示例：

```sh
./goblog files                    # 先看 ID
./goblog files delete 12          # 移到回收站，会要求确认；加 -y 跳过确认
./goblog files delete 12 --permanent   # 不进回收站，直接彻底删除
./goblog files prune              # 把没有被任何文章引用的附件移到回收站
```

命令行删除后，浏览器里打开着的“附件”页面会立刻自动更新，并弹出提示（不用刷新）。

### 回收站

- 在后台删除文章、页面或附件，都会先进入“写作台 → 回收站”，删除后页面顶部有“**撤销**”按钮。
- 回收站里可以按文章 / 附件筛选，逐个“恢复”或“彻底删除”，也可以“清空回收站”。
- 回收站里的文章前台看不到，也不计入分类、标签、归档和 RSS；恢复后分类、标签、链接都和原来一样。
- 回收站里的附件文件放在 `数据目录/trash/` 下；恢复时移回原处，原来的链接继续可用。
- 超过 `trash_days`（默认 30 天）的内容会自动彻底删除；设为 `0` 则一直保留。
- 完整备份会包含回收站里的内容。
- 命令行：

```sh
./goblog trash                    # 列出回收站
./goblog trash restore p12 f5     # 恢复文章 12 和附件 5
./goblog trash delete f5          # 彻底删除附件 5
./goblog trash empty              # 清空回收站
```

## 八、导出 PDF

- **多篇**：在“写作台 → 全部内容”勾选文章（可以全选，按住 Shift 可以连选一段），点“**导出 PDF**”直接下载。
- **单篇**：在列表里只勾选这一篇，再点“导出 PDF”。导出 PDF 只在勾选后弹出的批量操作条里，文章页、编辑页和列表的每一行都不放按钮。
- 想调整顺序（从早到晚 / 从新到旧）、要不要封面和目录，先点列表上方的“预览”，在预览页改好后点“下载 PDF”。
- 版式：A4 纸；多篇时有封面（站名、篇数、字数、时间范围）和**带页码的目录**，目录可以点击跳转；每篇另起一页，续页有页眉（站名 + 文章标题），页脚是“第几页 / 共几页”；左侧书签列出所有文章。
- 支持标题、段落、粗体斜体删除线、行内代码、代码块（太长自动换行）、引用、有序/无序/任务列表、表格（跨页时重复表头）、图片、附件下载卡片、链接。文字可以选中、复制、搜索。
- 默认文件名：单篇是文章标题，多篇是“站名-文章合集-日期”。一次最多导出 200 篇，草稿也可以导出（只有登录后才能下载）。
- PDF 由服务器直接生成，不依赖浏览器，也不需要在服务器上安装字体。程序里内置了思源黑体（Noto Sans CJK SC）的常用简繁汉字子集（约 1 万字），每份 PDF 只嵌入用到的字，文件很小。极少见的生僻字和 emoji 会显示为方框。
- 图片只嵌入本站上传的 JPG、PNG、GIF；外部图片和 WebP、SVG 会显示为一行可点击的“[图片]”链接。

## 九、评论

- **怎么评论**：文章底部有评论框，访客填昵称和内容就能发表，邮箱（不公开）和网址可不填；昵称、邮箱、网址会记在访客自己的浏览器里，下次不用再填。点某条评论下的“回复”就能回复它，回复都挂在同一楼下面。
- **评论方式**（站点设置 → 评论）：
  - 审核后显示（默认）：新评论先进“写作台 → 评论”的待审核列表，通过后才公开；
  - 直接显示：提交后立即显示，带 3 个以上链接的评论仍需审核；
  - 关闭评论：所有文章都不显示评论框，已有评论保留。
- 单篇文章可以在编辑页取消勾选“允许评论”。非公开文章只有登录后才能评论。
- **博主**：登录后在文章页直接评论或回复，显示“博主”标记、直接公开；文章页上也能看到待审核的评论，可以直接“通过”或“删除”。回复一条待审核的评论会同时通过它。
- **管理**：“写作台 → 评论”按待审核 / 已通过 / 垃圾评论筛选，可以通过、撤回、标为垃圾、删除（一楼会连同回复一起删除）、直接回复，也可以勾选多条批量操作。标签上的数字是待审核数量。
- **邮件通知**：有新评论时发邮件到配置文件里的第一个登录邮箱（每小时最多 20 封），可以在设置里关掉。
- **防刷**：隐藏的“蜜罐”字段、打开页面 3 秒内提交的直接丢弃、表单签名（防止别的网站代提交）、同一 IP 10 分钟最多 5 条、同一篇文章一天内不能发完全相同的内容。评论里的 HTML 会被转义，网址变成带 `nofollow` 的链接。
- 头像用昵称首字和固定颜色生成，不请求任何外部服务；博主用站点头像。
- 评论包含在备份里；文章彻底删除时评论一起删除。

## 十、自定义代码

“站点设置 → 自定义代码”有两栏：

- **自定义样式（CSS）**：调整前台的显示效果，例如 `.post-title { color: #c2410c; }`；也可以带着 `<style>` 标签粘贴，或用 `@import` 引入网络字体。
- **自定义脚本（JavaScript）**：可以直接写脚本，也可以粘贴统计平台给的整段 `<script src="https://…"></script>` 代码，外部脚本的属性（`async`、`defer`、`data-*` 等）会保留，域名会自动加进内容安全策略（CSP）；`onload` 之类的事件属性和 `<noscript>` 等其他 HTML 会被忽略，设置页会提示。

说明：

- 只加到前台页面（首页、文章、分类、归档、标签等），**写作台和登录页不加载**，所以写错了也不会把自己关在后台外面，回到设置页改掉就行。
- 代码以 `/custom.css`、`/custom.js` 两个文件提供，内容一改地址里的版本号就变，访客刷新即可看到最新效果。
- 每栏最多 200 KB，备份里也包含它们。
- 脚本会在你的网站上运行，请只粘贴可信的代码。

## 十一、数据、备份与恢复

数据目录里的文件：

| 文件 | 说明 |
| --- | --- |
| `blog.db` | SQLite 数据库：文章、标签、站点设置、登录会话。权限 600 |
| `secret.key` | 加密 SMTP 密码用的密钥（权限 600，不要外传；备份里不包含它） |
| `blog.db-wal`、`blog.db-shm` | SQLite 运行时文件，**不要手动删除** |
| `uploads/` | 上传的附件和头像 |
| `trash/` | 回收站里的附件文件 |
| `backups/` | 服务器上的备份：手动备份、自动备份，以及每次恢复前、新版程序升级数据库前自动保存的数据库（各保留最近 5 份）。权限 600 |
| `goblog.log` | 运行日志（登录记录、错误信息都在这里）。超过 10 MB 时自动清理，只留最近 5 MB |
| `goblog.pid` | 运行中的进程号 |

> 服务运行中不要直接复制 `blog.db`，请用下面的方法备份。

### 备份

后台的「备份」页面（写作台导航里的“备份”）：

- **立即备份**：选“完整备份”（数据库 + 所有附件、回收站里的附件和头像）或“仅数据库”（文件小，适合经常备份），点“**保存到服务器**”存进 `数据目录/backups`，或者点“**直接下载**”只下载到电脑、不在服务器上留一份。
- **自动备份**：选择每天或每周、几点、完整还是仅数据库、保留几份，保存即可。到点自动在服务器上备份，超出份数的旧自动备份会自动删除（手动备份不会被自动删）。服务器在那个时间关着的话，开机后一分钟内补上。页面上显示下次备份的时间；自动备份失败会在这里提示原因，日志里也有记录。
- **服务器上的备份**：列出所有备份（手动、自动、恢复前自动保存的），显示时间、大小、包含多少篇内容和附件，每份都可以**下载**、**一键恢复**、**删除**。

> 服务器上的备份和网站在同一块硬盘上。重要的数据请定期点“下载”存一份到别的地方（电脑、网盘），硬盘坏了才不至于全部丢失。

**命令行（适合定时任务）**：

```sh
./goblog backup                                   # 在当前目录生成 goblog-backup-日期.tar.gz（含附件）
./goblog backup /path/to/blog-$(date +%F).tar.gz  # 指定文件名
./goblog backup /path/to/blog.tar.gz --db-only    # 只备份数据库
./goblog backup /path/to/blog-$(date +%F).db      # 以 .db 结尾：直接导出一个数据库文件
```

> 如果配置了 `user = goblog`，`.db` 方式会以 goblog 用户写文件，所以目录要让 goblog 可写：
> `mkdir -p /var/lib/goblog/backups && chown goblog:goblog /var/lib/goblog/backups`

也可以用系统的定时任务备份到别的目录或挂载的网盘（`crontab -e`，每天凌晨 3 点）：

```sh
0 3 * * * /usr/local/bin/goblog -c /etc/goblog/goblog.conf backup /var/lib/goblog/backups/blog-$(date +\%F).tar.gz
```

### 恢复

**后台**：「备份」页面里，服务器上的备份点“恢复”即可；电脑上的备份文件在“从文件恢复”里选择（`.tar.gz` 备份包或 `.db` 数据库文件，旧版本下载的备份也可以），确认后上传，有进度条。

**命令行**（网站运行中也可以执行，恢复完网页立即生效）：

```sh
./goblog restore goblog-backup-xxxx.tar.gz      # 会要求确认
./goblog restore goblog-backup-xxxx.tar.gz -y   # 跳过确认
```

恢复时会：

- 用备份里的**文章、分类、标签、附件记录、站点设置（含头像）**替换现在的内容；
- 把备份里的附件文件放回 `uploads/`（已存在的同名文件跳过），**现有的附件文件不会被删除**；
- **当前登录和自动备份设置不受影响**（这两样不会被备份里的覆盖）；
- 恢复之前自动把当前数据库另存到 `数据目录/backups/before-restore-时间.db`（在备份列表里显示为“恢复前自动保存”），恢复错了点它的“恢复”就能回去；
- 附件文件会按备份里的状态放回原位或回收站（包括“仅数据库”的备份）；回收站里的内容重新开始计算保留天数；
- 备份文件损坏、不是 GoBlog 的备份、或者来自更新版本的程序时，会直接报错，现有数据不会改动。

> 通过 Nginx 上传较大的备份时，需要把 `client_max_body_size` 调大（例如 `2g`），否则会提示“文件太大”。程序本身允许最大 8 GB 的备份文件。

**迁移到新服务器**：在新服务器装好 GoBlog、配置好邮箱并启动，登录后台从备份恢复即可。
备份里不包含 `secret.key`：新服务器的配置文件里把 SMTP `password` 写成明文，启动时会自动重新加密。

### 退回旧版程序

新版程序升级过数据库之后，再换回旧版，旧版会拒绝启动并在日志里说明原因（数据不会被改动；从这个版本开始才有这个检查）。一般换回新版即可；一定要用旧版的话，恢复升级前自动保存的那份数据库（现在的数据库会先另存一份，升级之后写的内容不在里面）：

```sh
./goblog restore data/backups/before-upgrade-xxxx.db -y

# 容器：先停掉博客，再用旧版镜像执行一次恢复，然后启动旧版
podman stop goblog
podman run --rm -v /mnt/goblog:/data ghcr.io/你的用户名/goblog:旧版本号 restore /data/backups/before-upgrade-xxxx.db -y
```

### 从旧版本升级

- **旧的 JSON 版**：替换程序、生成配置文件并把 `data_dir` 指向原来的数据目录，启动时会自动把 `blog.json` 导入 SQLite（原文件改名为 `blog.json.imported` 保留）。
- **旧的密码登录版**：密码登录已经取消，配置好 SMTP 和白名单后用邮箱验证码登录即可；文章数据不受影响。
  以前的 `-addr`、`-data`、`-reset-password` 参数和 `BLOG_*` 环境变量都改由配置文件管理。

---

## 关于内置字体

导出 PDF 用的字体在 `fonts/` 目录，是从开源字体抽取的子集，许可证见同目录下的 `LICENSE-*.txt`：

- 思源黑体 Noto Sans CJK SC（Regular / Bold），SIL Open Font License 1.1
- DejaVu Sans Mono（代码），Bitstream Vera 许可

重新生成方法见 `tools/mkfont.py`（只有想换字体时才需要，编译不需要）。

## 本地开发

需要 Go 1.27 或更新版本：

```sh
go mod tidy              # 第一次需要，下载 SQLite 驱动
go run . init            # 生成 goblog.conf，编辑后：
go run . run             # 前台运行
go test ./...            # 运行测试（包含一个内置的模拟 SMTP 服务器，测试 STARTTLS 发信和整个登录流程）
```

| 文件 | 内容 |
| --- | --- |
| `main.go` | 命令行入口 |
| `daemon.go` | start / stop / restart / reload / status / run，PID 文件，降权运行 |
| `config.go` | 配置文件解析与模板 |
| `secret.go` | SMTP 密码加密（AES-256-GCM）与配置文件原地改写 |
| `mailer.go` | SMTP 发信（STARTTLS / SSL，PLAIN / LOGIN 认证） |
| `passkey.go`、`static/passkey.js` | 通行密钥（WebAuthn）登录 |
| `login_codes.go` | 在已登录的设备上显示验证码 |
| `otp.go` | 验证码生成、校验和频率限制 |
| `auth.go` | 登录会话、CSRF、防暴力破解 |
| `handlers.go` | 页面路由、登录、后台、上传、备份、RSS |
| `store.go` | SQLite 存储 |
| `conflict.go` | 同时编辑的冲突检查 |
| `schema.go` | 数据库版本检查，退回旧版时的处理 |
| `housekeeping.go` | 清理过大的日志和残留的临时文件 |
| `import_json.go` | 从旧版 blog.json 导入 |
| `markdown.go` | Markdown 渲染器 |
| `static/editor.js` | 所见即所得编辑器（HTML ↔ Markdown 互转、工具栏、快捷键、粘贴清理） |
| `templates/`、`static/` | 页面模板和 CSS/JS（编译时打包进二进制） |
| `deploy/` | Alpine 安装脚本和开机自启脚本 |
| `.github/workflows/build.yml` | GitHub 自动编译 |
