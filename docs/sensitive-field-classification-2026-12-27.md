# 生产敏感字段分类评估

评估时间：2026-12-27

范围：`192.168.0.34` 生产库 `srun4k` 与配置库 `ss_config`

结论：已完成基于真实表结构、字段注释、策略配置和聚合行数的分类评估。本报告只提出分批治理建议，没有修改生产策略，也没有迁移业务数据。

## 一、数据范围与统计

- `srun4k` 共 199 张基础表、2,120 个字段。
- 评估只读取 `information_schema` 元数据和 SQL 聚合计数，没有导出或展示业务字段值。
- `users` 共 43,790 行，`users_open_log` 共 63,806 行，`manager` 共 1 行，`iam_sessions` 共 298 行，`ipBindingToken` 共 1 行。
- `actual_people_num`、`register`、`contract_apply`、`contract_phone`、`visitors`、`visitores` 等候选表当前为空。

## 二、当前已配置策略

| 策略 | 表.字段 | 算法 | 数据行数 | 实际作用 |
| --- | --- | --- | ---: | --- |
| 1 | `actual_people_num.user_name` | AES | 0 | 表为空，策略已配置 |
| 2 | `actual_people_num.user_real_name` | SM4 | 0 | 表为空，策略已配置 |
| 5 | `users.email` | MASK_BEFORE_SPECIAL_CHARS | 15,002 个非空值 | 查询结果脱敏，不提供存储加密 |
| 6 | `users.user_real_name` | SM4 | 40,140 个非空值 | 字段存储加密已完成迁移 |
| 7 | `users.phone` | SM4_LIKE | 40,140 个非空值 | 字段存储加密并支持模糊查询 |

`users` 中另有 3,650 行没有真实姓名或手机号，因此加密后的 40,140 条与表总行数 43,790 不矛盾。

## 三、风险分级

### L1 直接身份、联系方式和认证凭据

此类字段可以直接识别自然人，泄露后可被用于定向攻击或身份冒用。存储层应优先加密，展示层按岗位需要脱敏。

认证凭据不能统一套用可逆字段加密。用户口令应使用强单向口令哈希。第三方系统密码、OTP 密钥、接口令牌和会话令牌应根据应用是否必须取回原值，采用单向哈希或独立密钥加密，并限制数据库读取权限。

### L2 账号、设备和会话关联标识

包括登录账号 `user_name`、上网账号、会话 ID、用户 MAC、用户 IP、运营商账号和管理员操作记录。单独看不一定属于直接身份信息，但与自然人关联后可以还原行为轨迹。

此类字段大量参与认证、在线表更新、日志关联和统计，适合先做访问控制、最小权限、生命周期和展示脱敏。是否逐字段加密需要结合查询方式和留存期限评估。

### L3 基础设施和普通业务字段

设备管理 IP、NAS/AP 地址、接口地址、文件路径、布尔开关、错误次数、金额、状态和时间戳不直接构成个人敏感信息。

`manager.must_change_password`、`users.user_allow_chgpass`、`manager_safe_set.pwd_error_count` 等名称包含密码相关词，但不保存口令或秘密，不应加入字段加密策略。

## 四、当前已有数据的高优先级发现

| 优先级 | 表.字段 | 非空值 | 风险类别 | 当前状态 | 建议 |
| --- | --- | ---: | --- | --- | --- |
| P0 | `users.cert_num` | 40,140 | 证件号码 | 未配置策略，需确认是否由应用层自行加密 | 先只读抽样确认存储形态，再评估 SM4 等值和关联查询兼容性 |
| P0 | `users.address` | 15,000 | 个人住址 | 未配置策略 | 核验查询方式后安排 SM4 加密迁移 |
| P0 | `users_open_log.user_real_name` | 60,156 | 真实姓名 | 未配置策略 | 确认数据来源与归档期限，评估加密或离线隔离存储 |
| P0 | `users_open_log.user_name` | 63,806 | 用户账号 | 未配置策略 | 限制访问，结合归档策略评估加密 |
| P0 | `users_open_log.operate_ip` | 63,806 | 操作来源 IP | 未配置策略 | 限制访问并缩短留存，必要时加密或仅保留脱敏值 |
| P1 | `users.email` | 15,002 | 邮箱 | 只有查询脱敏，存储层未加密 | 明确是否仍需邮箱检索和展示脱敏，再决定 SM4_LIKE 或应用层脱敏 |
| P0 | `iam_sessions.session_token`、`refresh_token` | 各 298 | 会话令牌 | 未配置策略，需确认是否明文入库 | 优先改为令牌哈希或应用层加密，并支持过期、吊销和轮换 |
| P0 | `ipBindingToken.token` | 1 | 北向接口令牌 | 未配置策略 | 支持轮换，按接口密钥管理，不以可逆明文长期保存 |
| P1 | `manager.password_hash` | 1 | 管理员口令哈希 | 已为哈希字段 | 核验口令哈希算法和成本参数，不应再做可逆加密 |
| P1 | `manager.password_reset_token`、`otp_secret`、`auth_key` | 0 | 重置令牌与密钥 | 当前为空 | 一旦启用相应功能，必须使用受控密钥和短生命周期 |
| P1 | `users.answer1` 至 `answer3` | 0 | 密保答案 | 当前为空 | 新功能启用前改为不可逆保护，避免直接保存答案 |
| 信息 | `actual_people_num` 两条策略 | 0 | 用户名、姓名 | 已配置 | 表保持为空时无需迁移，定期复核策略是否仍需要 |

`users_open_log.detail` 有 63,806 个非空值。该字段是无结构文本，无法只按列名判断是否包含身份信息，需要业务方抽样确认，本次未读取内容。

## 五、全库候选字段清单

### 1. 证件号码：10 个字段，9 张表

`contract_apply.id_card`、`contract_phone.id_card`、`online_product_user.cert_num`、`register.cert_num`、`register.user_cert_num`、`trouble.user_cert_num`、`users.cert_num`、`users_history.cert_num`、`visitores.cert_num`、`visitors.cert_num`

### 2. 真实姓名：15 个结构化姓名字段

`actual_people_num.user_real_name`、`bills.user_real_name`、`contract_apply.user_real_name`、`contract_phone.user_real_name`、`direct_ip.user_real_name`、`manager.real_name`、`operator_bind_log.user_real_name`、`pay_list.user_real_name`、`register.user_real_name`、`trouble.user_real_name`、`users.user_real_name`、`users_history.user_real_name`、`users_open_log.user_real_name`、`visitores.real_name`、`visitors.real_name`

`visitor_conference.name`、`meeting_invite_visitor.name` 从表注释看也是访客或联系人姓名，合计 17 个字段。

### 3. 联系方式：41 个字段，29 张表

`contract_apply.phone`、`contract_phone.phone`、`customer_address_book.mobile`、`customer_address_book.email`、`direct_ip.phone`、`manager.email`、`manager.mobile_phone`、`meeting_invite_visitor.contact_phone`、`meeting_invite_visitor.contact_email`、`mobile_phone_effective_user.mobile_phone`、`mobile_phone_history.mobile_phone`、`mobile_phone_invalid_user.mobile_phone`、`mobile_phone_new_user.mobile_phone`、`online_dial.mobile_phone`、`online_product_user.mobile_phone`、`online_radius.mobile_phone`、`operator_bind_log.mobile_phone`、`register.phone`、`register.email`、`register.user_email`、`srun_detail.mobile_num`、`srun_detail.mobile_phone`、`srun_detail_mobile_day.mobile_phone`、`srun_detail_mobile_month.mobile_phone`、`trouble.user_phone`、`trouble.mobile_phone`、`trouble.user_email`、`t_task.notify_email`、`t_user.email`、`users.phone`、`users.email`、`users.user_mobile_phone`、`users_bind_apply.mobile_phone`、`users_history.phone`、`users_history.email`、`user_products.mobile_phone`、`user_products_deleted.mobile_phone`、`visitor_conference.email`、`visitor_event.contact_phone`、`visitor_event.contact_email`、`visitor_white_list.phone`

`srun_detail.mobile_num` 为无注释的大整数字段，需要业务确认它保存的是号码还是统计值。

### 4. 个人地址：4 个字段，4 张表

`register.address`、`trouble.user_address`、`users.address`、`users_history.address`

`meeting_invite_visitor.address` 表示会议地点，`key_batch.file_address` 表示批次文件路径，`wifidog_gateway.interface_address` 表示接口地址，不归入个人地址。

### 5. 认证凭据、密钥、令牌和密保：34 个字段

第三方账号密码：`mobile_phone_effective_user.mobile_password`、`mobile_phone_history.mobile_password`、`mobile_phone_new_user.mobile_password`、`users_bind_apply.mobile_phone_password`

用户、访客和任务密码：`online_portal.user_password`、`portal_qrcode_records.password`、`register.user_password`、`saving_card.ka_passwd`、`t_user.password`、`t_user.salt`、`visitor_conference.password`、`visitor_face.password`

接口密钥和令牌：`authorization.appSecret`、`authorization.algoKey`、`hardware.secret_key`、`ipBindingToken.token`、`manager.auth_key`、`manager.otp_secret`、`manager.password_reset_token`、`phone_token.secret_key`、`tokens.token`

会话和临时票据：`iam_embed_tickets.session_token`、`iam_embed_tickets.ticket`、`iam_sessions.session_token`、`iam_sessions.refresh_token`、`visitor_activation_tasks.lease_token`

密保答案：`users.answer1`、`users.answer2`、`users.answer3`、`users_history.answer1`、`users_history.answer2`、`users_history.answer3`、`security.answer`

管理员口令哈希：`manager.password_hash`

### 6. 账号与在线日志关联字段

- 字段名精确匹配 `user_name` 或 `username` 的共有 67 个，分布在 65 张表。
- 上网和认证日志中的 `user_name`、`user_ip`、`user_mac`、`nas_ip`、`session_id` 能还原用户上网行为。
- 在线表包含 `online_radius`、`online_portal`、`online_pppoe`、`online_radius_dhcp`、`online_radius_proxy`、`ip_corresponding` 等用户 MAC、IP 和会话字段。
- 对话、故障和访客图片字段包括 `trouble.trouble_picture`。图片本体不在字段加密范围，应使用独立对象存储、访问签名和生命周期管理。

## 六、建议的治理批次

### 第一批：有真实数据且分类明确

1. 只读确认 `users.cert_num` 当前是否已由应用加密。如果没有，评估证件号等值查询和加密列关联限制后配置 SM4。
2. 评估 `users.address` 的写入、读取和导出路径，配置存储加密。
3. 复核 `users.email` 的查询和脱敏要求，明确仅展示脱敏是否满足合规要求。若要求落库密文，需要改为存储加密并在应用展示层脱敏。
4. 对 `users_open_log` 的姓名、账号和操作 IP 制定归档与保护方案。该表为历史溯源表，需先验证应用是否按这些字段进行 LIKE 或报表检索。
5. 核验 `iam_sessions` 和 `ipBindingToken` 的令牌存储形态，优先采用单向令牌哈希或独立密钥管理，并建立轮换流程。

以上变更执行前必须完成审批、备份、克隆库迁移、逐表校验和回滚演练。本次评估没有启用任何新策略。

### 第二批：当前为空但应用可写入的表

覆盖 `register`、`contract_apply`、`contract_phone`、`visitors`、`visitores`、`mobile_phone_*`、`trouble`、`users_history`、`customer_address_book`、`visitor_*` 等表。

这些表当前没有历史数据，适合在业务启用对应功能前先完成字段策略和兼容性测试，避免再次积累明文数据。必须逐表确认查询包含等值、LIKE、JOIN、排序还是聚合，再选择算法。

### 第三批：日志、统计和关联标识

`user_name`、用户 IP、用户 MAC、会话 ID 和运营商账号涉及大表、日志表和报表。直接对全部字段加密会影响在线认证和报表性能，并限制聚合与排序。

建议先按最小权限、访问审计、保留期限、归档和展示脱敏治理。确需存储加密时，按表和查询矩阵单独验证。

### 不建议纳入 jm 字段加密的字段

- `manager.must_change_password`、`users.user_allow_chgpass`、`manager_safe_set.pwd_error_count` 等布尔或计数类字段。
- `cas_auth_setting.ticket_effect` 等有效期配置。
- `user_clound_interaction.question_answer` 等公开问答内容，需按实际业务隐私要求单独判断。
- 基础设施 IPv4 范围、设备管理 IP、接口地址和普通业务时间、金额、状态字段。

## 七、评估边界

- 本报告完成的是敏感字段分类评估，不代表所有候选字段已经加密。
- 没有查阅业务明文、没有做内容识别，也没有臆测业务敏感等级。
- 无结构文本、JSON、图片和导出快照无法仅凭列名分类，仍需业务方和合规负责人确认。
- 是否纳入加密、采用何种算法和迁移批次，必须在业务兼容性验证和变更审批后确定。
