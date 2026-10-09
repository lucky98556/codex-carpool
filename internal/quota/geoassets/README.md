# ip2region 数据来源

本目录的 IPv4 / IPv6 XDB 取自 ip2region 项目仓库同一提交：

- 项目：https://github.com/lionsoul2014/ip2region
- 提交：`8104997908c98d2213e3b716bfc2b70113c2ba1e`
- 文件：`data/ip2region_v4.xdb`、`data/ip2region_v6.xdb`
- 数据目录提交时间：`2026-10-08T08:14:16Z`

`manifest.json` 保留该提交的 Git blob SHA 和文件字节数，启动时校验。
编译时两份 XDB 直接嵌入插件，不要求首次启动联网。

数据由该开源项目提供，不保证实时或城市级定位准确。地区格式为
`Country|Province|City|ISP|ISO alpha-2`，`0` 表示未知；不将旧格式的
大陆字段当作当前省份字段。运行时的手动在线更新只访问上述项目仓库。

项目许可原文见 `LICENSE.ip2region.md`，构建 ZIP 同时包含该许可。
