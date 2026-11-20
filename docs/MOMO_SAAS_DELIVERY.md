# MoMo SaaS 交付与试运营

OmniFlow 是客户和运营人员的入口。客户在原账号下开通工作区，回到控制台可以重新进入同一份对话。个人托管按固定期限购买，模型另按用量从指定钱包扣费。企业客户使用独立工作区、席位和钱包。

本次交付在 OmniFlow-API 和 MoMo-bot 两个仓库的 `codex/momo-saas` 分支。运行时、桌面品牌和工作区数据工具在 MoMo-bot，账号、购买页面、运营后台和数据库迁移在 OmniFlow-API。生产网站需要另外部署这两个版本。

## 选用预发布制品

OmniFlow 后台自带客户控制台与运营页面。本次本地制品以业务源码提交 `997e064eb` 构建，目录为 `backend/bin/momo-saas/`，包含以下文件；二进制和生成的网站资源均不提交 Git。复制到目标主机前可在该目录运行 `shasum -a 256 -c SHA256SUMS`（Linux 也可用 `sha256sum -c SHA256SUMS`）。

| 运行平台 | OmniFlow 后台可执行文件 |
| --- | --- |
| Apple 芯片 Mac | `omniflow-ops-darwin-arm64` |
| Linux x86-64 | `omniflow-ops-linux-amd64` |
| Linux ARM64 | `omniflow-ops-linux-arm64` |

三份可执行文件都经过两次构建，校验和一致。每个平台均在本地隔离环境启动过，实际返回的首页、`/setup`、`/admin/orders` 及七个静态资源与正式前端构建一致；Linux x86-64 在模拟环境验证。随制品保存 `README.md`、`build.env`、重建脚本和 `verification.log`，可追溯这次构建。

想从源码重建本机后台，在干净的交付分支使用项目锁定的依赖，在 **OmniFlow-API** 根目录运行：

```sh
(cd frontend && pnpm install --frozen-lockfile && pnpm run build)
mkdir -p backend/bin
MOMO_BUILD_COMMIT="$(git rev-parse HEAD)"
CGO_ENABLED=0 go -C backend build -mod=readonly -tags=embed -trimpath \
  -ldflags="-s -w -X main.Commit=$MOMO_BUILD_COMMIT" -o bin/omniflow-ops ./cmd/server
backend/bin/omniflow-ops -version
```

MoMo-bot 另有 Fleet 宿主使用的 `release/npm/momo-bot-0.1.173.tgz`，以及 Mac 桌面体验用的 `release/momo-oss/MoMo-bot-0.1.173-arm64.dmg`。客户通过浏览器即可进入云工作区，不需要在自己的设备安装 Fleet 或桌面程序。Mac 包已检查内容并启动过内置服务，尚未验收整套桌面界面的首次启动，也未完成 Developer ID 签名和公证。

桌面开发版和交付版的商业入口均指向同一个 OmniFlow 网站：设置里的账号入口打开 `/profile`，MoMo 云工作区入口打开 `/dashboard`，个人托管套餐打开 `/purchase?tab=hosting`。这些按钮使用系统浏览器，未登录的客户需要在网站登录；桌面本机数据和网站账号保持独立。未获购买资格或没有在售套餐时，托管页会说明暂无可购买的套餐，打开页面不会创建订单。全站关闭支付时，网站按原有规则返回控制台。

## 在预发布环境开通第一位客户

1. 用独立的 PostgreSQL、Redis 和测试账号运行 OmniFlow 并应用仓库迁移。如果从已有站点升级，可先按[数据库升级演练](verification/momo-migration-upgrade.md)在合成旧库验证迁移与原有账本。在模型目录启用一个能够走聊天接口、已设置价格及允许分组的选项。`MOMO_MODEL_ID` 填目录选项 ID。为 OmniFlow 生成独立的 `MOMO_MODEL_SIGNING_KEY`，只保存在服务端。首次联调可使用本地模拟模型。[工作区配置](MOMO_WORKSPACE.md#set-up-the-pilot)
2. 部署一台有独立用户磁盘配额的 Linux Fleet 主机。准备一个控制域名和一个工作区通配域名，两个入口都要有 HTTPS。在 Fleet 配置 `MOMO_PORTAL_ORIGIN` 和主机专属令牌，将同一主机的地址、工作区域名及令牌登记到 OmniFlow。多宿主可设置容量并逐台停止接收新客户。安装、离线备份和恢复步骤在 MoMo-bot 的 `docs/verification/momo-saas-linux.md`。[宿主注册](MOMO_WORKSPACE.md#configure-more-than-one-host)
3. 开启 `MOMO_TRIAL_DAYS`（1 至 30 天），在「管理后台 → 用户 → 更多 → MoMo 工作区」给测试账号授予试用。设置该账号可用的模型分组和测试余额。客户登录控制台，点击 MoMo、确认登录并发送一条消息。重复点击会回到同一工作区。若宿主满额，个人和企业入口都会显示等待状态，系统会自动重试。个人试用从首次就绪起算，试用本身不赠模型余额。[试用与暂停](MOMO_WORKSPACE.md#manage-a-customer-workspace)
4. 用第二个测试账号重复开通。检查客户只能进入自己的工作区，看不到对方的对话或附件。暂停其中一人并复核原会话和模型访问已被撤销，另一人的工作区应继续服务。恢复后原客户可重新登录，继续读取原有对话。[浏览器登录协议](MOMO_WORKSPACE.md#browser-sign-in-handoff)

个人和组织都从 `/dashboard` 进入，客户应选择自己的个人卡片或对应的企业组织。等待空位时重复进入仍使用原申请。企业组织按后台合约约定的到期日运行，排队不会把合约改成从首次就绪重新计期。

## 从试用转到收费

| 业务 | 在哪里操作 | 验收时核对 |
| --- | --- | --- |
| 个人托管 | 后台支付套餐发布一款 MoMo 托管商品，在后台按人民币元填写价格（例如 `1.00` 为 1 元），期限单位为天。调用 API 时 `price_minor` 才以人民币分计。获准的账号在 `/purchase?tab=hosting` 购买或手动续费。 | 托管订单保留购买时的价格、期限和资源。首次就绪开始计时，有效期内续费顺延，原工作区 ID 和模型钱包不变。 |
| 企业开通 | 在后台用户菜单为负责人建立 MoMo 组织合约，填写席位、到期时间和每月美元模型预算，为系统生成的企业付款账号入账。负责人在 `/dashboard` 的「MoMo 企业组织」邀请已有账号，填写对方在 `/profile` 的「个人资料」页复制的 OmniFlow 账号 ID。 | 负责人、管理员与普通成员按角色使用同一个组织工作区。财务角色只查账。多人同时接受邀请不能超售席位。 |
| 模型费 | 客户发消息后在后台用户的 MoMo 用量中查看结算。企业负责人和财务可在控制台查看本月预算、已结算和预留金额；两者合计达到预算的 80% 时会显示站内预警，也可按月导出 CSV。 | 按同一调用编号比对网关流水、企业钱包和导出金额。企业预算或余额不足应在模型派发前拒绝，员工余额保持原值。 |
| 客服和停机 | 按用户 ID 查托管权益、订单 ID、工作区宿主和运行状态。支付退款从原订单发起。 | 重复通知只履约一次。退款确认或最后一个有效期限到期后，访问关闭、工作区排队停机。人工暂停不会因收到支付回调被解除。 |

商品默认承诺一个工作区、一个 CPU 核、1 GiB 内存、4 GiB 磁盘。停止服务后 30 天内客户可以向客服申请导出对话文本。客服核对归属后交付用户和助手文本 JSONL，附件及运维备份不在该导出中。当前没有自动清除到期数据的任务。个人套餐为手动续费，企业席位和期限由后台合约维护。[托管条款和退款](MOMO_HOSTING_BILLING.md#terms-and-support) · [企业预算](MOMO_HOSTING_BILLING.md#organization-model-budget)

如果退款回执丢失，直连支付宝或微信支付可在原订单查询退款状态。EasyPay 缺少退款查询接口：管理员先在商户后台确认原单已全额退回，再从待退款订单选择「记录退款确认」，核对商户、商户订单号、交易号、金额，记录凭据编号和核对说明。OmniFlow 会留下操作人和订单审计，不会再向支付渠道发起退款。查不到成功凭证时保留待核状态。

## 重跑核心验收

在两个仓库检出交付分支，为 MoMo-bot 安装锁定的依赖。以下命令在 **OmniFlow-API** 根目录运行，`MOMO_CHECKOUT` 设为本机 MoMo-bot 的绝对路径。测试启动临时数据库，模拟商户和模型使用回环地址。

```sh
export MOMO_CHECKOUT=/absolute/path/to/MoMo-bot
CI=true go -C backend test -tags=integration ./internal/repository -run '^Test(Momo|DesktopApp)' -count=1
CI=true go -C backend test -tags=integration ./internal/service -run '^TestMomoHosting(PurchaseActivationRenewalAndRefund|AdminConfirmsOriginalEasyPayRefund)$' -count=1
```

上面的跨仓 HTTP 场景会启动真实 MoMo 服务、OmniFlow 登录和网关，使用本地模拟模型。要从空白 Chrome 窗口验证两个正式网页，先为两个仓库安装依赖并构建页面，准备 Chrome 和 `playwright-cli`，再在 **OmniFlow-API** 运行：

```sh
(cd "$MOMO_CHECKOUT" && pnpm exec vite build --mode momo-oss)
(cd frontend && pnpm run build)
export MOMO_PORTAL_DIST="$PWD/backend/internal/web/dist"
export MOMO_BROWSER_CLI="$(command -v playwright-cli)"  # 或填写已安装的可执行文件的绝对路径
test -x "$MOMO_BROWSER_CLI" && CI=true go -C backend test -tags=integration ./internal/repository -run '^TestMomoBrowserSettlesOrganizationCharge$' -count=1 -v
```

浏览器用测试账号在 OmniFlow 网页输入密码，确认授权后在 MoMo 输入第一条消息，刷新仍可读到对话。该消息只派发一次；企业钱包、网关流水、客服明细和月度 CSV 均记 0.00005000 美元，员工钱包未扣费。金额使用测试定价。接着把合约预算降至已结算额，再发一条消息，页面直接说明月度预算不足；模型没有收到第二次请求，也没有第二笔扣费。

在 **MoMo-bot** 根目录使用项目锁定的 pnpm 和 Node.js，安装 Chrome 与 `playwright-cli` 后可运行浏览器验收。

```sh
pnpm exec vite build --mode momo-oss
node --experimental-strip-types scripts/testing/momo-cloud-fixture.ts --browser
```

此验收使用真实 MoMo 页面和两个独立工作区，检查确认登录、发送、回复、刷新后读取、撤权和附件隔离。另有一项[并发开通演练](MOMO_WORKSPACE.md#capacity-burst-rehearsal)：用两个模拟 Fleet 端点连续三轮各处理 40 个客户的 80 次请求，30 个客户开通，其余 10 人等待容量；重复请求没有多开，多次提交也没有让托管期限叠加。实际 Ubuntu 主机上的资源限制、暂停、备份与恢复记录在 MoMo-bot 的 `docs/verification/momo-saas-linux.md`。npm、桌面和镜像各自的构建命令、平台和验证范围见同仓的 `docs/momo-oss-release.md`。

## 开放真实客户前

- 在目标域名验证浏览器信任的 HTTPS 和服务端回调，保存主机令牌、模型签名密钥、数据库及工作区备份。实测单台主机容量、故障时恢复耗时和账务差异，再决定首批人数。目标主机故障时在原归属上恢复，当前不会自动跨主机搬迁客户数据。
- 用商户沙箱完成实际准备采用的支付渠道回调、同笔退款查询及对账，记录负责人的处置流程。工作区首发只提供托管对话和附件，远程命令行、浏览器控制和桌面控制保持关闭。
- 核对 OmniFlow 采用的上游版本、实际模型线路的托管授权、品牌素材和最终对外制品。当前仓库同时保留了 LGPLv3 文本以及上游 README 的商业授权声明。实际商用安排由运营方依据这两份材料和渠道协议确认。[OmniFlow LICENSE](../LICENSE) · [上游 README 声明](../README.md)
