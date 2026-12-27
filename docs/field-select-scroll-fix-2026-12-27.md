# 新增字段下拉列表无法滚动修复

日期：2026-12-27

## 问题现象

“加解密策略 → 新增策略 → 新增字段”中，字段选择下拉列表在字段较多时会超出弹窗底部，列表无法滚动，导致后面的字段无法选择。

## 根因

`frontend/src/components/addDict.vue` 的 `q-select` 使用了旧写法 `:menu-props="{ maxHeight, contentClass, anchor, self }"`。当前项目使用 Quasar `2.16.4`，`q-select` 不支持 `menu-props`，只支持以下独立属性：

- `popup-content-class`
- `popup-content-style`
- `menu-anchor`
- `menu-self`

因此 `maxHeight`、滚动容器类和定位参数都没有作用到 `QMenu`，下拉列表按完整内容高度展开并越出弹窗。

## 修复

将 `addDict.vue` 的字段选择 `q-select` 改为 Quasar 2.16 支持的属性：

```vue
menu-anchor="bottom left"
menu-self="top left"
popup-content-class="field-select-scroll-menu"
:popup-content-style="{ maxHeight: 'min(320px, 50vh)' }"
```

`src/css/app.scss` 中已有的 `.field-select-scroll-menu` 样式负责限制最大高度并开启纵向滚动：

- `max-height: min(320px, 50vh) !important`
- `overflow-y: auto !important`
- `overscroll-behavior: contain`
- 自定义滚动条样式
- 选项最小高度 `44px`，与 `virtual-scroll-item-size="44"` 保持一致

## 验证

- 前端重新执行 `npm run build` 成功，无构建错误。
- 构建产物中已不存在 `menu-props`，确认包含 `popup-content-class`、`menu-anchor`、`menu-self` 和 `field-select-scroll-menu`。
- 线上页面资源 `EnDeStrate.7c5c6ea9.js` 返回 HTTP 200，包含新的菜单属性；全局样式 `index.e848d2ee.css` 返回 HTTP 200，包含 `max-height:min(320px,50vh)!important` 和 `overflow-y:auto!important`。
- 根模块 `go test ./... -count=1` 全部通过。
- 目标机单机验收 `summary pass=31 fail=0`。

## 部署

- 生产二进制：`/srun3/bin/jm`，SHA-256 `cd1c382392e6664aacba4ad52de3c2dba311bb211964aab06651819a71ea97b3`。
- 回滚目录：`/srun3/backup/jm-deploy-proxy-tls-20261227-144241/`。
- 安装包：`dist/jm-v2.0.0-linux-amd64.tar.gz`，SHA-256 `90e5a94858522beefaf25a85f59ac704590278611217575ef5e1eb3e02bf954c`。
- 安装包已同步到目标机 `/srun3/backup/` 并通过 `sha256sum -c`。
- 前端源码仍只保留在本地，未提交、未推送；仅将重新构建的资源嵌入 `modules/datasafe/web/dist` 并提交到 `jm` 仓库。
