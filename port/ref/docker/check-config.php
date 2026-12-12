<?php

// Checks that this checkout runs with the reference config, so up.sh can rewrite config/local.php
// and restore.sh can clear the cache.
// It reads the settings the way Mautic does (bootstrap.php with the .env files, paths.php,
// paths_local.php, the legacy app/config files, local.php, parameters_local.php,
// MAUTIC_CONFIG_PARAMETERS, "getenv(NAME)" values and the MAUTIC_* variables), but it does not
// boot the kernel, so a broken cache or a wrong DB password does not stop it.
// Usage (inside the web container, from the repo root):
//   php port/ref/docker/check-config.php '{"db_host":"db",...}'
// The JSON object holds the reference value of each key to check. A key that is not set passes.
// Exit 0: the config is the reference config, or it is not set yet. Exit 1: each problem on stderr.

declare(strict_types=1);

use Mautic\CoreBundle\Loader\ParameterLoader;

require 'app/config/bootstrap.php';

$root   = '/var/www/html';
$want   = json_decode($argv[1] ?? '', true, 512, JSON_THROW_ON_ERROR);
$errors = [];

// Files that only another setup writes. Each one can move the local config or override it.
foreach (['config/paths_local.php', 'app/config/paths_local.php', 'app/config/local.php', 'config/parameters_local.php', 'app/config/parameters_local.php'] as $f) {
    if (file_exists($root.'/'.$f) || is_link($root.'/'.$f)) {
        $errors[] = $f.' exists';
    }
}

$local = ParameterLoader::getLocalConfigFile($root.'/app', false);
if ($root.'/config/local.php' !== $local) {
    $errors[] = 'the local config file is '.$local;
}
// up.sh writes config/local.php. A symlink would send that write to another file.
if (realpath($root.'/config') !== $root.'/config') {
    $errors[] = 'config/ is a symlink';
}
if (is_link($local)) {
    $errors[] = 'config/local.php is a symlink';
}

if (!$errors) {
    try {
        $bag = new ParameterLoader($root.'/app')->getLocalParameterBag();
    } catch (Throwable $e) {
        fwrite(STDERR, 'cannot read the local config: '.$e->getMessage()."\n");
        exit(1);
    }
    foreach ($want as $key => $value) {
        // ParameterLoader::loadIntoEnvironment does not replace a MAUTIC_<KEY> that is already
        // in the environment, so that value wins over the local config.
        $name = 'MAUTIC_'.strtoupper($key);
        $env  = $_SERVER[$name] ?? getenv($name);
        if (false !== $env) {
            $have = $env;
        } else {
            $have = $bag->get($key);
            if (null === $have) {
                continue; // Not set yet: up.sh sets it, or Mautic uses the default.
            }
            // ConfigEnvVars::load: a value with "getenv(NAME)" becomes the value of NAME.
            if (!empty($have) && is_string($have) && preg_match('/getenv\((.*?)\)/', $have, $m)) {
                $have = (string) getenv($m[1]);
            }
        }
        $have = str_replace(['%mautic.application_dir%', '%kernel.project_dir%'], $root, (string) $have);
        if ($have !== (string) $value) {
            $errors[] = sprintf('%s is "%s", want "%s"', $key, $have, $value);
        }
    }
}

if ($errors) {
    fwrite(STDERR, implode("\n", $errors)."\n");
    exit(1);
}
echo "reference config\n";
