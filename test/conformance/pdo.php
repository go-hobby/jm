<?php
[$host,$port] = explode(':',getenv("JM_ADDR"));
foreach ([false,true] as $emulate) {
    $pdo = new PDO("mysql:host=$host;port=$port;dbname=demo;charset=utf8mb4", "demo", "demo_local_only", [
        PDO::ATTR_ERRMODE => PDO::ERRMODE_EXCEPTION,
        PDO::ATTR_EMULATE_PREPARES => $emulate,
    ]);
    $pdo->beginTransaction();
    $pdo->prepare("INSERT INTO jm_people(id,phone,note) VALUES(?,?,?)")->execute([9, "18881234567", "李四"]);
    $query = $pdo->prepare("SELECT phone,note FROM jm_people WHERE phone LIKE ?");
    foreach (["1888%", "%1234%", "18881234567"] as $pattern) {
        $query->execute([$pattern]);
        if ($query->fetch(PDO::FETCH_NUM) !== ["18881234567", "李四"]) {
            throw new RuntimeException("PDO mismatch");
        }
    }
    $pdo->rollBack();
    echo $emulate ? "PDO emulated OK\n" : "PDO native OK\n";
}
