<?php

// Merges a JSON object into config/local.php and rewrites it.
// Usage (inside the web container, from the repo root): php port/ref/docker/set-config.php '{"key":"value"}'
// Prints "changed" or "unchanged".

declare(strict_types=1);

$file    = 'config/local.php';
$updates = json_decode($argv[1] ?? '', true, 512, JSON_THROW_ON_ERROR);
if (!is_array($updates)) {
    fwrite(STDERR, "Argument must be a JSON object.\n");
    exit(1);
}

// A symlink would send the write to a file of another setup.
if (is_link($file) || is_link(dirname($file))) {
    fwrite(STDERR, "$file or its dir is a symlink. Refusing to write through it.\n");
    exit(1);
}

$parameters = [];
if (file_exists($file)) {
    include $file;
}

$merged = array_replace($parameters, $updates);
if ($merged === $parameters && file_exists($file)) {
    echo "unchanged\n";
    exit(0);
}

ksort($merged);
file_put_contents($file, "<?php\n\$parameters = ".var_export($merged, true).";\n");
echo "changed\n";
