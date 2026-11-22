# 第三方组件与许可

应用包内 `app/bin/<arch>/` 下的可执行文件与共享库来自 Debian 12 (bookworm) 官方仓库，
仅作为运行时依赖随包分发，未做任何修改。

| 组件 | 版本 | 用途 | 许可 |
| --- | --- | --- | --- |
| libwebp / cwebp / gif2webp | 1.5.0（bookworm-backports） | WebP 编解码 | BSD-3-Clause |
| libsharpyuv | 1.5.0 | libwebp 色度处理 | BSD-3-Clause |
| libwebpmux / libwebpdemux | 1.5.0 | 动图与元数据处理 | BSD-3-Clause |
| libpng16 | 1.6.39 | PNG 解码 | libpng License（zlib 风格） |
| libjpeg-turbo | 2.1.5 | JPEG 解码 | BSD-3-Clause / IJG |
| libtiff | 4.5.0 | TIFF 解码 | libtiff License（BSD 风格） |
| libgif | 5.2.1 | GIF 解码 | MIT |
| zlib | 1.2.13 | 压缩 | zlib License |
| liblzma | 5.4.1 | libtiff 依赖 | Public Domain |
| libzstd | 1.5.4 | libtiff 依赖 | BSD-3-Clause 或 GPL-2.0（双许可） |
| libdeflate | 1.14 | libtiff 依赖 | MIT |
| libLerc | 4.0.0 | libtiff 依赖 | Apache-2.0 |
| libjbig | 2.1 | libtiff 依赖 | **GPL-2.0-or-later** |
| libstdc++ / libgcc | 12.2.0 | libLerc 依赖 | GPL-3.0 + GCC Runtime Library Exception |

说明：

- `libjbig` 与 `libstdc++` 仅因 libtiff 的链接依赖而被加载，应用本身不使用 JBIG 压缩。
  若需要严格规避 GPL 依赖，可移除 TIFF 支持并重新构建不带 libtiff 的 cwebp。
- 各组件完整许可文本可在对应 Debian 源码包的 `debian/copyright` 中查看：
  <https://packages.debian.org/bookworm/>。

应用自身的 Go 代码与前端页面不包含上述组件的代码，仅通过进程调用与动态链接使用。
