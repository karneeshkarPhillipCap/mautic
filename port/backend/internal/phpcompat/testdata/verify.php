<?php

/*
 * Live PHP side of the Go cipher tests: Go encrypts and PHP decrypts, PHP
 * encrypts and Go decrypts, with the same code as Mautic (see mautic.php).
 *
 * Input (stdin): a JSON list of requests.
 *   {"op":"decrypt","key":"<secret_key>","data":"<EncryptionHelper value>"}
 *   {"op":"encrypt","key":"<secret_key>","ser_b64":"<base64 of serialize($v)>"}
 * Output (stdout): a JSON list of results, in the same order.
 *   decrypt: {"ok":true,"ser_b64":"<base64 of serialize(result)>"} or {"ok":false,"error":"<class>"}
 *   encrypt: {"ok":true,"data":"<EncryptionHelper value>"}
 */

declare(strict_types=1);

error_reporting(E_ALL);
ini_set('serialize_precision', '-1');

require __DIR__.'/mautic.php';

use PhpCompatFixture\EncryptionHelper;

$requests = json_decode((string) stream_get_contents(STDIN), true, 512, JSON_THROW_ON_ERROR);
$results  = [];
foreach ($requests as $r) {
    $helper = new EncryptionHelper($r['key']);
    try {
        $results[] = match ($r['op']) {
            'decrypt' => ['ok' => true, 'ser_b64' => base64_encode(serialize($helper->decrypt($r['data'])))],
            'encrypt' => ['ok' => true, 'data' => $helper->encrypt(unserialize(base64_decode($r['ser_b64']), ['allowed_classes' => false]))],
        };
    } catch (Throwable $e) {
        $results[] = ['ok' => false, 'error' => $e::class];
    }
}
echo json_encode($results, JSON_THROW_ON_ERROR | JSON_UNESCAPED_SLASHES), "\n";
