<?php

// Prints, as JSON, the local config file and the DB and upload settings that the app uses in this checkout.
// It loads them the way Mautic does: bootstrap.php (the .env files), paths.php and paths_local.php,
// the legacy app/config/local.php, and the MAUTIC_* environment variables.
// Usage (inside the web container, from the repo root): php port/ref/docker/effective-config.php

declare(strict_types=1);

use Mautic\CoreBundle\Loader\ParameterLoader;

require 'app/config/bootstrap.php';

$keys  = ['db_host', 'db_name', 'db_user', 'upload_dir'];
$local = ParameterLoader::getLocalConfigFile((string) realpath('app'), false);
$out   = ['local_config' => $local];

if (is_file($local)) {
    $kernel = new AppKernel($_SERVER['APP_ENV'], (bool) $_SERVER['APP_DEBUG']);
    $kernel->boot();
    foreach ($keys as $key) {
        $out[$key] = (string) $kernel->getContainer()->getParameter('mautic.'.$key);
    }
    $kernel->shutdown();
} else {
    // Not installed yet. Only an environment value (real or from a .env file) can redirect the install.
    foreach ($keys as $key) {
        $out[$key] = (string) ($_SERVER['MAUTIC_'.strtoupper($key)] ?? '');
    }
}

echo json_encode($out, JSON_THROW_ON_ERROR | JSON_UNESCAPED_SLASHES), "\n";
