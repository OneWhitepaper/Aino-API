# 管理员内置模型工作台

正式页面为 `/admin/desktop-models`，复用 `AppLayout` 和现有管理员路由校验。
系统设置的旧位置改为跳转入口，其保存请求不再发送 `desktop`，避免覆盖独立页面的更新。

## 数据与保存

- `GET /api/v1/admin/settings/desktop` 读取真实目录。
- `PUT /api/v1/admin/settings/desktop` 整体替换目录，只写入原有的五个 `desktop.*` 设置键。
- 请求必须提供 `enabled`、`models`、`credential_ttl_seconds`；默认模型 ID 可以为 `null`。
- 服务器沿用原有目录、分组、模型白名单、图片权限、默认模型和凭据有效期校验，并记录设置审计。
- 页面先维护内存草稿，点击“保存配置”才写入服务器。失败保留草稿；离开页面或关闭浏览器时提示未保存修改。
- 正式代码没有模型样例、离线回退或本地持久化。目录关闭、空目录、读取失败是不同状态。

## 兼容规则

既有目录 ID 在编辑时保持固定，避免破坏桌面端会话引用。文本与生图分别设置默认值；文本默认值要求工具调用能力及人工确认的 Agent 验证。更换实际模型、分组、平台或协议会重置验证状态；移除模型或取消其默认资格时清除相应默认值。

生图固定使用 Images API，保留原有质量档位和分组图片生成权限。目录成员身份控制模型发布，全局开关控制整个目录；数据协议不增加单模型启用开关。凭据有效期仍为 300–3600 秒，只影响临时凭据。

`DesktopModelImporter` 保留真实分组聚合、账号来源选择、协议选择、白名单、去重、容量限制、部分失败及取消过期请求的逻辑。导入来源不绑定实际推理账号。价格、用户权限、订阅和扣费策略继续由既有服务决定。

`CatalogDialog` 使用原生 modal dialog；共用 `Select` 在 dialog 内打开时将下拉菜单放在最近的 dialog 内，保证搜索、键盘和点击不被原生 modal 的 inert 层拦截。

## 验证

新增页面和 API 测试位于 `src/views/admin/__tests__/DesktopModelsView.spec.ts`、`src/api/__tests__/admin.desktopSettings.spec.ts`。
后端用例位于 `internal/service/setting_desktop_admin_test.go`、`internal/handler/admin/setting_handler_desktop_test.go`。
本地视觉验收夹具隔离于忽略目录 `.taste-skill`，不进入正式构建，也不访问线上设置。

## Gemini / Nano Banana 生图

生图分组导入、模型编辑、默认生图模型和桌面凭证支持 Gemini 平台。分组仍需开启图片生成权限；导入模型只选择分组，不固定上游账号。

桌面端继续请求 `/v1/images/generations` 或 `/v1/images/edits`。服务器转换为 Gemini 原生 `generateContent`，并把图片转换为 `data[].b64_json`。`response_format=url` 同时提供图片 data URL；异步接口沿用原有对象存储与任务轮询。API Key、OAuth 和 Vertex 账号复用现有 Gemini 调度和鉴权。

支持文本生图、multipart 图片编辑、data URL 和公开 HTTP(S) 图片编辑输入。远程图片经选中账号的代理下载，复用公网地址及重定向校验；不携带上游密钥。输入图片最多 14 张，转换后请求最多 20 MB。

每次请求生成一张图片（`n=1`），支持 `auto`、`1K`、`2K`、`4K` 和常用 Images API 尺寸。像素尺寸映射为 Gemini 的比例与分辨率档，具体像素由上游返回；2.5 Flash Image 只支持 1K。质量只提供 `auto`，流式、蒙版和无 Gemini 对应的专有参数会在调用前报错。

账单保留原有分组定价、模型映射和付款来源，使用返回图片的实际张数及尺寸；思考图片不作为交付图片收费，无图、拦截和损坏数据不记成功生图。转换后的请求与已有资金预留绑定，修改模型、增加图片数或重复派发仍会被拒绝。异步图片账单保存可恢复的 Gemini 计费快照。

回归测试：前端 `DesktopModelImporter.spec.ts`、`DesktopModelsView.spec.ts`；后端 `gemini_images_bridge_test.go`、`gemini_images_test.go`、`desktop_image_models_test.go` 和 `setting_desktop_admin_test.go`。使用模拟上游，不发送付费生图请求。
