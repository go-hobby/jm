# SQL HINT 按语句控制加密与脱敏

## 语法

代理兼容 ShardingSphere 风格的块注释 HINT：

```sql
/* SHARDINGSPHERE_HINT: ENCRYPT=false, MASK=false */
SELECT phone, email FROM users WHERE id = 1;
```

同时支持 Java 版本使用的别名和大小写：

```sql
/* ShardingSphere hint: mask=false, encrypt=true */
SELECT phone, email FROM users WHERE id = 1;
```

## 参数

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `ENCRYPT` | `true` | `false` 时跳过当前语句的加密、解密、密文列改写和加密审计值配对 |
| `MASK` | `true` | `false` 时跳过当前语句的查询结果脱敏 |
| `SKIP_SQL_REWRITE` | `false` | Java 兼容项；设为 `true` 时跳过当前语句的加密改写 |

参数不区分大小写，布尔值支持 `true/false`、`1/0`、`on/off`、`yes/no`。非法布尔值会直接返回 SQL HINT 错误，不会静默按默认值执行。

## 作用域

- 只作用于包含 HINT 的单条 SQL 语句。
- 多语句查询中每条语句分别解析自己的 HINT。
- 预处理语句在 `COM_STMT_PREPARE` 时确定 HINT，后续多次 `COM_STMT_EXECUTE` 保持相同策略。
- 服务端游标继续使用预处理语句保存的密钥/脱敏标志。
- 普通注释和字符串字面量中的 `SHARDINGSPHERE_HINT` 不会被识别为 HINT。
- 识别出的 HINT 注释会从发送给后端的 SQL 中移除；审计的原始 SQL 保留完整 HINT。

## 组合行为

| ENCRYPT | MASK | 行为 |
| --- | --- | --- |
| `true` | `true` | 默认，执行加密/解密和脱敏 |
| `true` | `false` | 正常解密，但跳过脱敏 |
| `false` | `true` | 跳过加密/解密改写；若返回列配置了脱敏，仍按脱敏算法处理 |
| `false` | `false` | 原样访问物理列，不加密、不解密、不脱敏 |

## 注意事项

`ENCRYPT=false` 会直接访问物理存储值。对已加密字段执行写入时，应用必须自行提供正确密文，否则可能把明文写入密文字段。该能力只应提供给明确理解数据存储格式的可信 SQL 调用方，不建议开放给普通业务用户。

## 验证

- 引擎单元测试覆盖默认行为、`ENCRYPT=false`、`MASK=false`、Java 别名、字符串内伪 HINT、非法布尔值。
- 行转换单元测试验证跳过脱敏后返回解密明文，跳过解密后返回物理密文。
- 兼容矩阵新增 `hint_skip_encrypt` 和 `hint_skip_mask` 用例，通过真实代理和后端数据库验证 HINT 生效。
