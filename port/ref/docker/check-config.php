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
    // The env view: the container reads each key from MAUTIC_<KEY>. ParameterLoader does not
    // replace a MAUTIC_<KEY> that is already in the environment, so that value wins over the
    // local config, and a "getenv(NAME)" value becomes the value of NAME (ConfigEnvVars::load).
    $norm = static fn ($v): string => str_replace(['%mautic.application_dir%', '%kernel.project_dir%'], $root, (string) $v);
    foreach ($want as $key => $value) {
        $name = 'MAUTIC_'.strtoupper($key);
        $env  = $_SERVER[$name] ?? getenv($name);
        if (false !== $env) {
            $have = $env;
        } else {
            $have = $bag->get($key);
            if (null === $have) {
                continue; // Not set yet: up.sh sets it, or Mautic uses the default.
            }
            if (!empty($have) && is_string($have) && preg_match('/getenv\((.*?)\)/', $have, $m)) {
                $have = (string) getenv($m[1]);
            }
        }
        if ($norm($have) !== (string) $value) {
            $errors[] = sprintf('%s is "%s", want "%s"', $key, $norm($have), $value);
        }
    }

    // The kernel view: the dirs that cache:clear and the kernel write, after symlinks.
    // $real resolves the part of the path that exists, so a symlinked var/cache shows up.
    $real = static function (string $path): string {
        $rest = '';
        while (!file_exists($path) && !is_link($path) && '/' !== $path && '.' !== $path) {
            $rest = '/'.basename($path).$rest;
            $path = dirname($path);
        }
        $r = realpath($path);

        return (false === $r ? $path.' (a broken link)' : $r).$rest;
    };
    $env       = (string) ($_SERVER['APP_ENV'] ?? 'prod');
    $kernelDir = static function (string $key, string $default) use ($bag, $root): string {
        // AppKernel::getCacheDir and getLogDir: the local config value as it is, with only
        // %kernel.project_dir% replaced, or the default when it is empty.
        $v = $bag->get($key);

        return $v ? str_replace('%kernel.project_dir%', $root, rtrim((string) $v, '/')) : $default;
    };
    $dirs = [];
    if (isset($want['cache_path'])) {
        $cache                    = $kernelDir('cache_path', $root.'/var/cache');
        $dirs['kernel cache dir'] = [$cache.'/'.$env, $want['cache_path'].'/'.$env];
    }
    if (isset($want['log_path'])) {
        $dirs['kernel log dir'] = [$kernelDir('log_path', $root.'/var/logs'), $want['log_path']];
    }
    if (isset($want['tmp_path'])) {
        // TwigEnvVars: MAUTIC_TWIG_CACHE_DIR is tmp_path."/twig", from the local config merged
        // with the defaults, unless it is already in the environment.
        $twig = $_SERVER['MAUTIC_TWIG_CACHE_DIR'] ?? getenv('MAUTIC_TWIG_CACHE_DIR');
        if (false === $twig) {
            $twig = new ParameterLoader($root.'/app')->getParameterBag()->get('tmp_path').'/twig';
        }
        $dirs['Twig cache dir'] = [$norm($twig), $want['tmp_path'].'/twig'];
    }
    foreach ($dirs as $what => [$have, $value]) {
        if ($real($have) !== $value) {
            $errors[] = sprintf('the %s is "%s", want "%s"', $what, $real($have), $value);
        }
    }

    // AppKernel::boot: the table prefix is MAUTIC_TABLE_PREFIX, or db_table_prefix of the local
    // config as it is when that is empty.
    if (isset($want['db_table_prefix'])) {
        $prefix = (string) ($_SERVER['MAUTIC_TABLE_PREFIX'] ?? '') ?: (string) $bag->get('db_table_prefix', '');
        if ($prefix !== (string) $want['db_table_prefix']) {
            $errors[] = sprintf('the table prefix is "%s", want "%s"', $prefix, $want['db_table_prefix']);
        }
    }
}

if ($errors) {
    fwrite(STDERR, implode("\n", $errors)."\n");
    exit(1);
}
echo "reference config\n";
