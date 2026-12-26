<?php

return [
    PDO::MYSQL_ATTR_SSL_CA => '/etc/pki/ca-trust/source/anchors/jm-internal-ca.crt',
    PDO::MYSQL_ATTR_SSL_VERIFY_SERVER_CERT => true,
];
