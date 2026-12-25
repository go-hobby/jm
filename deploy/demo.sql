CREATE TABLE IF NOT EXISTS jm_people (
    id BIGINT UNSIGNED PRIMARY KEY,
    phone VARCHAR(32),
    note VARCHAR(64),
    email VARCHAR(128)
);
INSERT IGNORE INTO jm_people (id, phone, note, email)
VALUES (1, '13800138000', '张三', 'abc@example.org');
SELECT * FROM jm_people;
