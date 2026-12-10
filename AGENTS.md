# codex-carpool 项目规则入口

修改 `cmd/codex-carpool/web/`、面板 HTML、CSS、交互或主题适配前，必须先读取 [`.agents/INDEX.md`](.agents/INDEX.md)。

涉及 CPA 管理面板中的弹窗、按钮、表格、输入框、明暗主题或响应式布局时，必须同时使用 `.agents/skills/cpa-panel-style-isolation/SKILL.md`，并遵守宿主样式隔离规则。

## CPA 版本基线

- 涉及 CPA 接口、插件 SDK、插件能力或宿主联调时，先查 [CLIProxyAPI 官方 Releases](https://github.com/router-for-me/CLIProxyAPI/releases/latest)，确认最新正式版及其版本标签。
- 以最新正式版的 SDK、插件协议和实际 CPA 宿主作为开发与验收基线。项目中已锁定的依赖、本机缓存和历史验证记录用于核对版本差异。涉及旧版兼容时，补测相应版本。
- 交付时写明实际验证的 CPA 版本。最新正式版尚未完成联调时，明确说明缺失的验证和原因。

