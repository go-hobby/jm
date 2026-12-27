# MySQL 8.4 与协议兼容性验证

日期：2026-12-27

## 一、实现范围

本批次按“先建立矩阵，再逐项落地”的顺序补齐以下协议能力：

| 能力 | 实现 |
| --- | --- |
| XA 事务 | 支持 `XA START/BEGIN`、`END`、`PREPARE`、`COMMIT`、`ROLLBACK`、`RECOVER` 透传，跟踪会话 XA 状态；XA 未结束时禁止连接复用、切库和配置重载 |
| 服务端游标 | 支持预处理语句的 `CURSOR_TYPE_READ_ONLY`、`COM_STMT_FETCH` 和 `COM_STMT_RESET`，二进制行继续执行解密和脱敏 |
| MySQL 8.4 认证 | 后端连接支持 `CLIENT_MULTI_RESULTS`和真实 MySQL 8.4 `caching_sha2_password`；前端可通过 `JM_FRONTEND_AUTH_PLUGIN=caching_sha2` 启用 `caching_sha2_password`，默认保持 `mysql_native_password` |
| 多语句 | `CLIENT_MULTI_STATEMENTS` 按引号、注释和分号拆分，最多 256 条，逐条规划、执行和审计 |
| 多结果与存储过程 | 后端启用 `CLIENT_MULTI_RESULTS`，正确传播 `SERVER_MORE_RESULTS_EXISTS`，支持 `CALL` 返回多个结果集 |
| 会话变量 | 支持 `SET @user_var = ...` 透传，多语句之间保持会话状态 |
| 复杂 SQL 扩展 | 增加明文 JOIN、同构加密列等值 JOIN、加密子查询和保护存储过程投影的兼容测试；跨库语句和部分加密聚合仍明确拒绝 |

前端 `caching_sha2_password` 模式优先使用 TLS 证书中的 RSA 私钥，不存在时在进程内生成 2048 位 RSA 密钥。该模式不替代默认原生认证，部署方应按客户端能力选择。

## 二、兼容矩阵工具

新增 `test/compat/main.go`，覆盖：

- 基础查询和预处理。
- 保存点回滚。
- XA 提交和回滚。
- 服务端游标分批读取与重置。
- `caching_sha2_password` 客户端连接。
- 多语句、多结果、存储过程和会话状态。
- 明文 JOIN、加密列 JOIN、加密子查询。
- 跨库语句和加密分组聚合的明确限制。

## 三、目标机矩阵结果

在 `192.168.0.34` 使用隔离 MariaDB、TLS 代理和加密备份运行：

### 默认原生认证模式

```text
SUMMARY pass=13 limit=3 fail=0
```

`caching_sha2_password` 用例在原生认证模式下记录为 `LIMIT`，其余 13 项通过。

### `JM_FRONTEND_AUTH_PLUGIN=caching_sha2` 模式

```text
SUMMARY pass=14 limit=2 fail=0
```

仍保留的两项限制：

- `cross_database`：跨库语句明确拒绝。
- `encrypted_group`：部分加密聚合表达式尚不支持。

### 真实 MySQL 8.4 验证

使用 MySQL 8.4.10 和 TLS 完成以下验证：

- 后端 `TestMySQL84CachingSHA2Backend` 集成测试通过。
- MySQL 8.4 命令行客户端以 `caching_sha2_password` 连接启用 `caching_sha2` 的代理通过。
- 原生模式下按默认认证和显式 `mysql_native_password` 连接均通过。

## 四、真实 SQL 失败样本

最近 24 小时生产审计中成功 SQL 为 493,885 条，失败 18 条。失败原因分布：

- 连接中断 7 条。
- 不支持 SQL 3 条。
- `FUNCTION srun4k.current_database does not exist` 3 条。
- 受保护列表达式不支持 2 条。
- 缺少默认值、表不存在、锁超时各 1 条。

后续复杂 JOIN 和子查询扩展继续以真实失败 SQL 频次为依据，不盲目放宽保护列语义。

## 五、测试命令

```sh
go test ./... -count=1
go test -race ./... -count=1
```

根模块和后端集成测试全部通过。兼容矩阵在目标机隔离环境执行，测试结束后不保留隔离 MariaDB 数据目录。

## 六、仍存在的兼容边界

- 单逻辑库、单 MySQL/MariaDB 后端。
- 跨库语句和跨库事务不支持。
- `SERVER_STATUS_MORE_RESULTS_EXISTS` 已支持，但依赖一次性消费完所有结果集；客户端中途放弃结果时连接会被销毁。
- 不同算法或不同密钥的加密列 JOIN 仍有限制。
- 部分复杂子查询、加密分组、聚合和存储过程内部访问仍会拒绝。
- 原厂 `ProxyFunctionalRegression`、`SqlRuleMatrix`、Yii2 和四个原 PHP 项目验收集仍缺失，本报告不等同于原厂认证。
