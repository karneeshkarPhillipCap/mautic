<?php

/*
 * Writes the golden fixtures for the Go phpcompat packages from REAL PHP output.
 *
 * Run from this directory with the host PHP CLI (8.3, ext-openssl):
 *
 *     php gen.php
 *
 *     php gen.php serialize    (one fixture only)
 *
 * It writes phpfn.json, serialize.json, clickthrough.json, cipher.json and
 * doctrinearray.json.
 * mautic.php copies the Mautic helpers under test, so this runs without vendor/.
 *
 * Fixture encoding: bytes are base64 ("..._b64"), ints are decimal strings,
 * floats are the 16 hex digits of their IEEE-754 bits.
 * A value tree ("desc") is one of:
 *   {"t":"N"} {"t":"b","v":bool} {"t":"i","v":"123"} {"t":"d","v":"3ff0000000000000"}
 *   {"t":"s","v":b64} {"t":"a","e":[[key, desc], ...]} with key {"i":"5"} or {"s":b64}
 *   {"t":"O","id":n,"c":b64 class,"p":[[b64 name, desc], ...]}
 *   {"t":"r","id":n}  (the object with that id again)
 */

declare(strict_types=1);

error_reporting(E_ALL);
ini_set('serialize_precision', '-1');
ini_set('precision', '14');
ini_set('unserialize_max_depth', '4096');

if (PHP_VERSION_ID < 80300) {
    fwrite(STDERR, "PHP 8.3 or later is required\n");
    exit(1);
}

const OUT_DIR = __DIR__;

function out(string $name, array $data): void
{
    $data = ['generator' => 'gen.php', 'php_version' => PHP_VERSION] + $data;
    $json = json_encode($data, JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES | JSON_THROW_ON_ERROR);
    file_put_contents(OUT_DIR.'/'.$name, $json."\n");
    fwrite(STDERR, sprintf("wrote %s (%d bytes)\n", $name, strlen($json)));
}

function b64(string $s): string
{
    return base64_encode($s);
}

function fbits(float $f): string
{
    return bin2hex(pack('E', $f));
}

/** Class name of an object as serialize() writes it. */
function serializedClass(object $o): string
{
    $s = serialize($o);
    if (!preg_match('/^O:(\d+):"/', $s, $m)) {
        throw new RuntimeException('not an O: object: '.$s);
    }

    return substr($s, strlen($m[0]), (int) $m[1]);
}

/** @param array<int,int> $ids */
function desc(mixed $v, array &$ids, int $depth = 0): array
{
    if ($depth > 5000) {
        throw new RuntimeException('recursive value');
    }
    switch (true) {
        case null === $v:
            return ['t' => 'N'];
        case is_bool($v):
            return ['t' => 'b', 'v' => $v];
        case is_int($v):
            return ['t' => 'i', 'v' => (string) $v];
        case is_float($v):
            return ['t' => 'd', 'v' => fbits($v)];
        case is_string($v):
            return ['t' => 's', 'v' => b64($v)];
        case is_array($v):
            $e = [];
            foreach ($v as $k => $x) {
                $e[] = [is_int($k) ? ['i' => (string) $k] : ['s' => b64($k)], desc($x, $ids, $depth + 1)];
            }

            return ['t' => 'a', 'e' => $e];
        case is_object($v):
            $oid = spl_object_id($v);
            if (isset($ids[$oid])) {
                return ['t' => 'r', 'id' => $ids[$oid]];
            }
            $ids[$oid] = $id = count($ids) + 1;
            $p         = [];
            foreach ((array) $v as $k => $x) {
                if ('__PHP_Incomplete_Class_Name' === $k && $v instanceof __PHP_Incomplete_Class) {
                    continue;
                }
                $p[] = [b64((string) $k), desc($x, $ids, $depth + 1)];
            }

            return ['t' => 'O', 'id' => $id, 'c' => b64(serializedClass($v)), 'p' => $p];
    }
    throw new RuntimeException('unsupported type '.get_debug_type($v));
}

function descOf(mixed $v): array
{
    $ids = [];

    return desc($v, $ids);
}

/**
 * unserialize($s, ['allowed_classes' => false]) with its warnings.
 *
 * @return array{ok: bool, value: mixed, warnings: list<string>}
 */
function unser(string $s): array
{
    $w = [];
    set_error_handler(static function (int $no, string $msg) use (&$w): bool {
        $w[] = $msg;

        return true;
    });
    try {
        $r = unserialize($s, ['allowed_classes' => false]);
    } finally {
        restore_error_handler();
    }

    return ['ok' => !(false === $r && 'b:0;' !== $s), 'value' => $r, 'warnings' => $w];
}

/** Maps a PHP warning to the Go serialize.WarningKind name. */
function warnKind(string $msg): string
{
    return match (true) {
        str_contains($msg, 'Extra data starting at offset')         => 'extra_data',
        str_contains($msg, 'Numerical result out of range')         => 'int_range',
        str_contains($msg, 'has no unserializer')                   => 'no_unserializer',
        str_contains($msg, "Unserializing the 'S' format is deprecated") => 's_deprecated',
        default                                                     => 'other: '.$msg,
    };
}

require __DIR__.'/mautic.php';

use PhpCompatFixture\ArrayType;
use PhpCompatFixture\ClickthroughHelper;
use PhpCompatFixture\EncryptionHelper;
use PhpCompatFixture\OpenSSLCipher;
use PhpCompatFixture\Serializer;

/** Runs $fn and describes the result or the exception class. */
function outcome(callable $fn): array
{
    try {
        $v = $fn();
    } catch (Throwable $e) {
        return ['ok' => false, 'error' => $e::class];
    }

    return ['ok' => true, 'desc' => descOf($v)];
}

/*
 * ---------------------------------------------------------------------------
 * serialize.json
 * ---------------------------------------------------------------------------
 */

#[AllowDynamicProperties]
class MauticLikeEntity
{
    public $id         = 7;
    protected $name    = 'n';
    private $secret    = "s\0x";
    public ?array $tags = ['a', 'b'];
}

class ChildEntity extends MauticLikeEntity
{
    private $secret = 'child';
    public $extra   = 1.5;
}

function serializeValues(): array
{
    $o       = new stdClass();
    $o->a    = 1;
    $o->{'7'} = 'seven';
    $shared  = new stdClass();
    $self    = new stdClass();
    $self->me = $self;
    $dyn     = new MauticLikeEntity();
    $dyn->dynamic = [1];
    $all = '';
    for ($i = 0; $i < 256; ++$i) {
        $all .= chr($i);
    }
    $deep = 'leaf';
    for ($i = 0; $i < 50; ++$i) {
        $deep = [$deep];
    }

    return [
        'null'             => null,
        'true'             => true,
        'false'            => false,
        'int zero'         => 0,
        'int neg'          => -42,
        'int max'          => PHP_INT_MAX,
        'int min'          => PHP_INT_MIN,
        'float 0.1'        => 0.1,
        'float 1.0'        => 1.0,
        'float -0'         => -0.0,
        'float 1e25'       => 1e25,
        'float INF'        => INF,
        'float -INF'       => -INF,
        'float NAN'        => NAN,
        'string empty'     => '',
        'string ascii'     => 'hello "world";',
        'string utf8'      => "Grüße 日本語 🎉",
        'string all bytes' => $all,
        'string invalid utf8' => "\xff\xfe\xc3",
        'string serialized-looking' => 's:3:"abc";a:1:{i:0;N;}',
        'array empty'      => [],
        'array list'       => [1, 'two', 3.0, null, false],
        'array assoc'      => ['b' => 1, 'a' => 2, '' => 3],
        'array mixed keys' => [5 => 'a', 'x' => 'b', 'c', -3 => 'd', 'e', '05' => 'f', '-0' => 'g', '9223372036854775808' => 'h'],
        'array numeric string keys' => ['5' => 'int', '-5' => 'neg', '0' => 'zero'],
        'array nested'     => ['a' => ['b' => ['c' => ['d' => []]]], 'list' => [[1, 2], [3, [4, [5]]]]],
        'array deep 50'    => $deep,
        'array unicode keys' => ['ключ' => 'значение', '键' => ['值']],
        'array binary keys' => ["\0" => 1, "a\0b" => 2, "\xff" => 3],
        'mautic form field properties' => [
            'list' => ['list' => [['label' => 'One', 'value' => 'one'], ['label' => 'Two & "2"', 'value' => 'two']]],
            'placeholder' => '', 'size' => 5, 'multiple' => 0, 'syncList' => 0,
        ],
        'mautic report columns' => ['columns' => ['l.id', 'l.email', 'l.date_added'], 'tableOrder' => [['column' => 'l.id', 'direction' => 'DESC']]],
        'mautic utm tags' => ['utmSource' => null, 'utmMedium' => 'email', 'utmCampaign' => 'Spring 2026', 'utmContent' => null],
        'mautic lead list filters' => [[
            'glue' => 'and', 'field' => 'email', 'object' => 'lead', 'type' => 'email',
            'operator' => '!empty', 'properties' => ['filter' => null], 'display' => null,
        ]],
        'stdClass'         => $o,
        'stdClass empty'   => new stdClass(),
        'shared objects'   => [$shared, $shared, [$shared]],
        'object self ref'  => $self,
        'object private protected dynamic' => $dyn,
        'object inherited private' => new ChildEntity(),
        'objects in props' => (function () use ($shared) {
            $x = new stdClass();
            $x->list = [$shared, 2];
            $x->again = $shared;

            return [$x, $shared, $x];
        })(),
        'ip details' => ['city' => 'Göteborg', 'region' => '', 'zipcode' => '411 01', 'latitude' => 57.7072, 'longitude' => 11.9668, 'isp' => '', 'organization' => '', 'timezone' => 'Europe/Stockholm', 'extra' => ''],
        'floats in array'  => [0.30000000000000004, 1e15, 1e16, 1e17, 0.0001, 1e-5, 5e-324, 1.7976931348623157e308, 123456789012345678.0, -1.5, 100.0],
    ];
}

/** Values the decoder must parse the way PHP does (input, PHP result). */
function unserializeInputs(): array
{
    return [
        // scalars
        'N;', 'N', 'N:', 'N;;', 'b:0;', 'b:1;', 'b:2;', 'b:01;', 'b:1', 'b:;', 'i:0;', 'i:-0;', 'i:+5;', 'i:007;',
        'i:00000000000000000000000000001;', 'i:9223372036854775807;', 'i:-9223372036854775808;',
        'i:9223372036854775808;', 'i:-9223372036854775809;', 'i:99999999999999999999999;', 'i:;', 'i:-;', 'i:+-1;',
        'i:1.5;', 'i:1x;', 'i:1', 'i: 1;', 'i:1 ;',
        'd:0.1;', 'd:1;', 'd:-1.5;', 'd:+1.5;', 'd:.5;', 'd:5.;', 'd:00.5;', 'd:1e5;', 'd:1E+5;', 'd:1e-5;', 'd:1.5E+25;',
        'd:1e400;', 'd:-1e400;', 'd:1e-400;', 'd:INF;', 'd:-INF;', 'd:NAN;', 'd:+INF;', 'd:-NAN;', 'd:inf;', 'd:nan;',
        'd:0x1A;', 'd:.;', 'd:1e;', 'd:1_0;', 'd:1.5E+;', 'd:;', 'd:-;', 'd:1', 'd:-0;', 'd:5e-324;', 'd:2.4703282292062328e-324;',
        's:0:"";', 's:3:"abc";', 's:3:"ab";', 's:3:"abcd";', 's:3:"abc"', 's:3:"abc":', 's:01:"a";', 's:+1:"a";', 's:-1:"a";',
        's:18446744073709551617:"a";', 's:18446744073709551616:"";', 's:99999999999:"a";', "s:4:\"a\0\"b\";", 's:1:"""; ',
        'S:1:"\41";', 'S:2:"\4A";', 'S:1:"\\\\";', 'S:3:"a\62c";', 'S:1:"\4x";', 'S:1:"\ff";', 'S:1:"\FF";',
        // arrays
        'a:0:{}', 'a:0:{} ', "a:0:{}\n", ' a:0:{}', 'a:0:{}}', 'a:1:{i:0;i:1;}', 'a:01:{i:0;i:1;}', 'a:+1:{i:0;i:1;}', 'a:-0:{}',
        'a:00000000000000000000001:{i:0;i:1;}', 'a:18446744073709551617:{}', 'a:1:{i:0;i:1;}}', 'a:1:{i:0;i:1}', 'a:1:{i:0;i:1;',
        'a:1:{i:0;s:1:"a"}', 'a:1:{i:0;}', 'a:2:{i:0;i:1;}', 'a:1:{i:0;i:1;i:1;i:1;}', 'a:5:{i:0;i:1;}', 'a:1:{i:0;a:0:{}}',
        'a:2:{i:0;a:0:{}i:1;i:1;}', 'a:1:{s:1:"a";N;}', 'a:1:{N;i:1;}', 'a:1:{b:1;i:1;}', 'a:1:{d:1;i:1;}', 'a:1:{a:0:{};i:1;}',
        'a:1:{r:1;i:1;}', 'a:1:{R:1;i:1;}', 'a:1:{S:1:"\41";i:1;}', 'a:1:{S:1:"1";i:1;}', 'a:1:{S:1:"\4x";i:1;}',
        'a:2:{i:0;i:1;i:0;i:2;}', 'a:2:{s:1:"5";i:1;i:5;i:2;}', 'a:3:{s:1:"5";i:1;s:2:"-5";i:2;s:1:"0";i:3;}',
        'a:6:{s:2:"05";i:1;s:2:"-0";i:2;s:2:"+5";i:3;s:2:" 5";i:4;s:2:"00";i:5;s:19:"9223372036854775808";i:6;}',
        'a:2:{s:19:"9223372036854775807";i:1;s:20:"-9223372036854775808";i:2;}', 'a:1:{i:9223372036854775808;i:1;}',
        'a:2:{i:5;i:1;s:1:"x";i:2;}', 'a:1:{i:0;E:7:"Foo:Bar";}', 'E:7:"Foo:Bar";', 'x:1;', 'i:1;x', 'a:1:{i:0;i:1;}a', 'b:1;R:1;',
        // objects
        'O:3:"Foo":0:{}', 'O:3:"Foo":0:{}}', 'O:3:"Foo":0XY}', 'O:3:"Foo":0:XY}', 'O:3:"Foo"X0:{}', 'O:3:"Foo":0:{', 'O:3:"Foo":0;{}',
        'O:3:"Foo": 0:{}', 'O:3:"Foo":0 :{}', 'O:3:"Foo":1:{s:1:"a";i:1;', 'O:3:"Foo":9999999999999999999:{}', 'O:0:"":0:{}',
        'O:+3:"Foo":0:{}', 'O:-3:"Foo":0:{}', 'O:01:"A":0:{}', 'O:18446744073709551617:"A":0:{}', 'O:3:"Fo":0:{}', 'O:2:"\\F":0:{}',
        'O:3:"Fo\\":0:{}', 'O:3:"A\\B":0:{}', 'O:2:"1A":0:{}', 'O:1:"-":0:{}', "O:2:\"\x80\xff\":0:{}", "O:3:\"F\x7fo\":0:{}",
        'O:1:"A":-:{}', 'O:1:"A":+:{}', 'O:1:"A":+-0:{}', 'O:1:"A":-1:{}', 'O:1:"A":-0:{}', 'O:1:"A"::{}', 'O:1:"A":01:{s:1:"a";i:1;}',
        'O:1:"A":+1:{s:1:"a";i:1;}', 'O:1:"A":00000000000000000000000001:{s:1:"a";i:1;}', 'O:1:"A":1:{i:7;i:1;}', 'O:1:"A":1:{N;i:1;}',
        'O:1:"A":1:{d:1;i:1;}', 'O:1:"A":1:{b:1;i:1;}', 'O:1:"A":1:{s:0:"";i:1;}', "O:1:\"A\":1:{s:1:\"\0\";i:1;}",
        "O:1:\"A\":1:{s:3:\"\0*\0\";i:1;}", "O:3:\"Foo\":2:{s:6:\"\0*\0bar\";i:1;s:8:\"\0Foo\0baz\";i:2;}", 'O:1:"A":1:{S:1:"\41";i:1;}',
        'O:1:"A":2:{s:1:"x";i:1;s:1:"x";i:2;}', 'O:8:"stdClass":1:{s:1:"a";i:1;}', 'O:8:"DateTime":0:{}', 'O:1:"a":0:{}',
        'O:22:"__PHP_Incomplete_Class":0:{}', 'O:22:"__PHP_Incomplete_Class":1:{s:1:"a";i:1;}',
        'O:1:"A":1:{s:27:"__PHP_Incomplete_Class_Name";s:1:"B";}', 'O:1:"A":2:{s:1:"x";i:1;s:27:"__PHP_Incomplete_Class_Name";s:1:"B";}',
        'O:1:"A":1:{s:27:"__PHP_Incomplete_Class_Name";i:1;}', 'O:1:"A":2:{s:1:"x";i:1;s:27:"__PHP_Incomplete_Class_Name";i:1;}',
        'O:1:"A":2:{s:27:"__PHP_Incomplete_Class_Name";i:1;s:1:"x";i:1;}', 'O:1:"A":1:{s:27:"__PHP_Incomplete_Class_Name";N;}',
        'O:1:"A":1:{s:27:"__PHP_Incomplete_Class_Name";a:0:{}}', 'O:1:"A":1:{s:27:"__PHP_Incomplete_Class_Name";s:0:"";}',
        'O:1:"A":2:{s:27:"__PHP_Incomplete_Class_Name";s:1:"B";s:27:"__PHP_Incomplete_Class_Name";i:1;}',
        'C:3:"Foo":0:{}', 'C:3:"Foo":2:{ab}', 'C:3:"Foo"::{}', 'C:3:"Foo":1:{}}', 'C:3:"Foo":2:xab}', 'C:3:"Foo":2:{ab;', 'C:3:"Foo":3:{ab}',
        'C:3:"Foo":1:{ab}', 'C:3:"Foo":0:{;', 'C:3:"Foo":-1:{}', 'C:3:"Foo":0:x}', 'C:3:"Foo":0XY}', 'C:+1:"A":0:{}', 'C:1:"A":+0:{}',
        'C:1:"A":-0:{}', 'C:1:"A":-:{}', 'C:1:"A":00:{}', 'C:1:"A":9223372036854775808:{}', 'a:1:{i:0;C:1:"A":0:{}}',
        // references
        'r:1;', 'R:1;', 'a:1:{i:0;r:1;}', 'a:2:{i:0;i:1;i:1;r:2;}', 'a:2:{i:0;i:1;i:1;R:2;}', 'a:2:{i:0;i:1;i:1;R:3;}',
        'a:2:{i:0;i:1;i:1;R:0;}', 'a:2:{i:0;i:1;i:1;R:02;}', 'a:2:{i:0;i:1;i:1;R:+2;}', 'a:2:{i:0;i:1;i:1;R:2}',
        'a:3:{i:0;O:3:"Foo":0:{}i:1;r:2;i:2;R:3;}', 'a:3:{i:0;O:3:"Foo":0:{}i:1;R:2;i:2;R:3;}', 'a:3:{i:0;O:3:"Foo":0:{}i:1;r:2;i:2;r:3;}',
        'a:3:{i:0;i:5;i:0;i:6;i:1;R:2;}', 'a:3:{i:0;i:5;i:0;i:6;i:1;R:3;}', 'a:3:{i:0;a:1:{i:0;i:7;}i:0;i:6;i:1;R:3;}',
        'a:3:{i:0;i:5;i:1;R:2;i:0;i:6;}', 'a:3:{i:0;O:3:"Foo":0:{}i:0;i:6;i:1;r:2;}', 'a:2:{i:0;O:3:"Foo":1:{s:1:"p";r:2;}i:1;r:2;}',
        'a:2:{i:0;a:1:{i:0;i:1;}i:1;R:2;}', 'a:2:{i:0;a:1:{i:0;i:1;}i:1;R:3;}', 'a:2:{i:0;O:1:"A":0:{}i:1;R:2;}',
        'a:2:{i:0;O:1:"A":0:{}i:1;r:3;}', 'a:2:{i:0;O:1:"A":0:{}i:1;r:1;}', 'a:2:{i:0;O:1:"A":0:{}i:0;R:2;}', 'a:2:{i:0;O:1:"A":0:{}i:0;r:2;}',
        'a:2:{i:0;i:1;i:0;R:2;}', 'a:2:{i:0;O:1:"A":0:{}i:1;r:18446744073709551618;}',
        'O:1:"A":1:{s:1:"x";R:1;}', 'O:1:"A":1:{s:1:"x";r:1;}', 'O:3:"Foo":1:{s:1:"p";R:1;}',
        'O:1:"A":3:{s:1:"x";i:1;s:1:"y";i:2;s:1:"x";R:3;}', 'O:1:"A":3:{s:1:"x";i:1;s:1:"y";i:2;s:1:"x";R:2;}',
        'O:1:"A":1:{s:1:"a";O:1:"B":1:{s:1:"b";r:1;}}', 'O:1:"A":1:{s:1:"a";O:1:"B":1:{s:1:"b";R:1;}}',
        'O:1:"A":1:{s:1:"a";a:1:{i:0;R:1;}}', 'a:1:{i:0;a:1:{i:0;a:1:{i:0;O:1:"A":1:{s:1:"a";r:2;}}}}',
        'a:2:{i:0;O:1:"A":1:{s:1:"p";a:1:{i:0;i:9;}}i:1;R:4;}', 'a:2:{i:0;O:1:"A":1:{s:1:"p";a:1:{i:0;i:9;}}i:1;R:3;}',
        'a:2:{i:0;O:1:"A":1:{s:27:"__PHP_Incomplete_Class_Name";s:1:"B";}i:1;R:3;}',
        'a:2:{i:0;O:1:"A":2:{s:27:"__PHP_Incomplete_Class_Name";s:1:"B";s:1:"x";i:5;}i:1;R:4;}',
        'a:2:{i:0;s:1:"B";i:1;O:1:"A":1:{s:27:"__PHP_Incomplete_Class_Name";R:2;}}',
        'a:3:{i:0;C:1:"A":0:{}i:1;r:2;i:2;R:2;}',
    ];
}

/** Inputs where PHP accepts an R: reference to an array that is still being parsed. Go rejects them. */
function inProgressRefInputs(): array
{
    return [
        'a:1:{i:0;R:1;}',
        'a:2:{i:0;O:1:"A":0:{}i:1;R:1;}',
        'a:1:{i:0;a:1:{i:0;R:1;}}',
        'a:1:{i:0;a:1:{i:0;R:2;}}',
        'a:1:{i:0;R:18446744073709551617;}',
        'O:1:"A":1:{s:1:"a";a:1:{i:0;R:2;}}',
    ];
}

/** Long inputs, written as prefix x n . middle . suffix x n. */
function repeatInputs(): array
{
    return [
        ['a:1:{i:0;', 4096, 'i:1;', '}'],
        ['a:1:{i:0;', 4097, 'i:1;', '}'],
        ['a:1:{i:0;', 4096, 'a:0:{}', '}'],
        ['a:1:{i:0;', 4096, 'O:1:"A":0:{}', '}'],
        ['a:1:{i:0;', 4095, 'O:1:"A":0:{}', '}'],
        ['a:1:{i:0;', 4096, 'C:1:"A":0:{}', '}'],
        ['O:1:"A":1:{s:1:"a";', 4096, 'i:1;', '}'],
        ['O:1:"A":1:{s:1:"a";', 4097, 'i:1;', '}'],
    ];
}

function unserCase(string $in): array
{
    $r    = unser($in);
    $case = ['in_b64' => b64($in), 'ok' => $r['ok']];
    if ($r['ok']) {
        $case['warnings'] = array_map('warnKind', $r['warnings']);
        $case['desc']     = descOf($r['value']);
        $case['reser_b64'] = b64(serialize($r['value']));
    }

    return $case;
}

/** Seeded random mutations of valid serialized strings: a differential test. */
function mutations(array $seeds, int $count, ?callable $case = null): array
{
    $case ??= unserCase(...);
    mt_srand(20261211);
    $alphabet = str_split('0123456789:;{}"aisdObCrRNSE.-+eE\\ x');
    $outs     = [];
    $seen     = [];
    while (count($outs) < $count) {
        $s = $seeds[mt_rand(0, count($seeds) - 1)];
        for ($ops = mt_rand(1, 3); $ops > 0; --$ops) {
            $len = strlen($s);
            $at  = mt_rand(0, max(0, $len - 1));
            $s   = match (mt_rand(0, 5)) {
                0 => substr_replace($s, $alphabet[mt_rand(0, count($alphabet) - 1)], $at, 1),
                1 => substr_replace($s, $alphabet[mt_rand(0, count($alphabet) - 1)], $at, 0),
                2 => substr_replace($s, '', $at, 1),
                3 => substr($s, 0, $at),
                4 => substr_replace($s, substr($s, $at, mt_rand(1, 12)), mt_rand(0, $len), 0),
                5 => substr_replace($s, (string) mt_rand(0, 3), $at, 1),
            };
        }
        if ('' === $s || isset($seen[$s])) {
            continue;
        }
        $seen[$s] = true;
        try {
            $c = $case($s);
            if (null !== $c) {
                $outs[] = $c;
            }
        } catch (RuntimeException) {
            // A recursive array from an R: reference: Go rejects these by design.
        }
    }

    return $outs;
}

function floatCases(): array
{
    $fs = [0.0, -0.0, 1.0, -1.0, 0.1, 0.5, 2.5, 100.0, 1e14, 1e15, 1e16, 1e17, 1e18, 1e21, 1e22, 1e23, 1e25,
        0.001, 0.0001, 0.00001, 1e-7, 5e-324, 2.2250738585072014e-308, 1.7976931348623157e308,
        0.30000000000000004, 1 / 3, 2 / 3, 12345.6789, 123456789012345678.0, 9007199254740993.0, 9007199254740992.0,
        99999999999999999.0, 999999999999999.9, 9999999999999998.0, 1.5e300, 4.35, 0.07, 1e-4, 9.999999999999999e-5,
        123e18, 1.2345678901234567e-5, PHP_INT_MAX + 0.0, (float) PHP_INT_MIN, INF, -INF, M_PI, M_E, 57.7072, 11.9668];
    // Neighbours of the powers of ten where the format switches.
    foreach ([1e-5, 1e-4, 1e15, 1e16, 1e17, 1e18] as $p) {
        $bits = unpack('J', pack('E', $p))[1];
        foreach ([-2, -1, 1, 2] as $d) {
            $fs[] = unpack('E', pack('J', $bits + $d))[1];
        }
    }
    mt_srand(4242);
    for ($i = 0; $i < 3000; ++$i) {
        $f = unpack('E', random_bytes_seeded(8))[1];
        if (!is_nan($f)) {
            $fs[] = $f;
        }
    }
    for ($i = 0; $i < 1000; ++$i) {
        $fs[] = mt_rand(-1000000, 1000000) / 10 ** mt_rand(0, 12);
        $fs[] = mt_rand() * 10.0 ** mt_rand(-30, 30);
    }
    $out = [];
    foreach ($fs as $f) {
        $s = serialize($f);
        $out[] = ['bits' => fbits($f), 'text' => substr($s, 2, -1)];
    }
    // NAN has many bit patterns; PHP writes all of them as NAN.
    $out[] = ['bits' => fbits(NAN), 'text' => substr(serialize(NAN), 2, -1)];

    return $out;
}

/** Deterministic bytes from mt_rand, so the fixture is stable across runs. */
function random_bytes_seeded(int $n): string
{
    $s = '';
    for ($i = 0; $i < $n; ++$i) {
        $s .= chr(mt_rand(0, 255));
    }

    return $s;
}

function serializerDecodeInputs(): array
{
    return [
        'b:0;', 'b:0;extra', 'b:1;', 'b:1;extra', 'N;', 'i:1;x', 'a:0:{}trailing', 'C:3:"Foo":0:{}', 'a:1:{i:0;C:3:"Foo":0:{}}',
        'O:3:"Foo":0:{}', 'O:+3:"Foo":0:{}', 'a:1:{i:0;O:3:"Foo":0:{}}', 'x;O:1:"', 's:8:"x;O:1:"A";',
        's:9:"x}O:12:"y";', 's:6:"O:1:"A";', ' O:1:"A":0:{}', 'a:1:{i:0;s:3:"abc";}', '', 'b:0', 'garbage',
        'i:99999999999999999999;', 'a:1:{s:1:"k";d:1.5;}',
    ];
}

function genSerialize(): void
{
    $marshal = [];
    $seeds   = [];
    foreach (serializeValues() as $name => $v) {
        $s         = serialize($v);
        $seeds[]   = $s;
        $marshal[] = ['name' => $name, 'desc' => descOf($v), 'ser_b64' => b64($s)];
    }
    $unser = [];
    foreach (unserializeInputs() as $in) {
        $seeds[] = $in;
        $unser[] = unserCase($in);
    }
    foreach (repeatInputs() as [$pre, $n, $mid, $suf]) {
        $r = unser(str_repeat($pre, $n).$mid.str_repeat($suf, $n));
        $unser[] = [
            'rep'      => ['pre' => $pre, 'n' => $n, 'mid' => $mid, 'suf' => $suf],
            'ok'       => $r['ok'],
            'warnings' => array_map('warnKind', $r['warnings']),
        ];
    }
    $rejects = [];
    foreach (inProgressRefInputs() as $in) {
        $r = unser($in);
        if (!$r['ok']) {
            throw new RuntimeException('expected PHP to accept '.$in);
        }
        $rejects[] = ['in_b64' => b64($in)];
    }
    out('serialize.json', [
        'marshal'            => $marshal,
        'unserialize'        => $unser,
        'in_progress_refs'   => $rejects,
        'mutations'          => mutations($seeds, 6000),
        'floats'             => floatCases(),
        'serializer_decode'  => array_map(
            static fn (string $in): array => ['in_b64' => b64($in)] + outcome(static fn () => Serializer::decode($in)),
            serializerDecodeInputs(),
        ),
    ]);
}

/*
 * ---------------------------------------------------------------------------
 * clickthrough.json
 * ---------------------------------------------------------------------------
 */

function clickthroughArrays(): array
{
    return [
        'empty'      => [],
        'email hit'  => ['source' => ['email', 12], 'email' => 12, 'stat' => '5f1e2d3c4b5a6', 'lead' => 34, 'channel' => ['email' => 12], 'utmTags' => ['utmSource' => null, 'utmCampaign' => 'Spring 2026']],
        'sent time'  => ['sent_time' => 1765400000],
        'plus slash' => ['source' => ['email', 0], 'email' => 0, 'stat' => 'abc0def~>?'],
        'unicode'    => ['ключ' => 'значение', 'emoji' => '🎉', 'ws' => " a b	"],
        'nested'     => ['a' => ['b' => ['c' => [1, 2.5, true, null]]]],
        'focus'      => ['source' => ['focus', 3], 'focus_id' => 3, 'lead' => '9'],
    ];
}

function genClickthrough(): void
{
    $encode = [];
    $decode = [];
    $add    = static function (string $name, string $in, bool $urlDecode) use (&$decode): void {
        $decode[] = ['name' => $name, 'in' => $in, 'url_decode' => $urlDecode]
            + outcome(static fn () => ClickthroughHelper::decodeArrayFromUrl($in, $urlDecode));
    };
    foreach (clickthroughArrays() as $name => $arr) {
        $enc      = ClickthroughHelper::encodeArrayForUrl($arr);
        $encode[] = ['name' => $name, 'desc' => descOf($arr), 'out' => $enc];
        // What a PHP caller receives after Symfony/parse_str decoded the query string.
        parse_str('ct='.$enc, $q);
        $add($name.' raw', $enc, true);
        $add($name.' raw no-urldecode', $enc, false);
        $add($name.' after parse_str', $q['ct'], true);
        $add($name.' after parse_str no-urldecode', $q['ct'], false);
    }
    $b = static fn (string $s): string => base64_encode($s);
    $cases = [
        'empty string'              => '',
        'base64 of 0'               => $b('0'),
        'base64 of 00'              => $b('00'),
        'not base64'                => '!!!!',
        'one char'                  => 'Y',
        'uppercase A prefix'        => $b('A:1:{i:0;i:1;}'),
        'string value'              => $b('s:3:"abc";'),
        'b:0 value'                 => $b('b:0;'),
        'array with object'         => $b('a:1:{i:0;O:3:"Foo":0:{}}'),
        'array with C object'       => $b('a:1:{i:0;C:3:"Foo":0:{}}'),
        'array with object text'    => $b('a:1:{i:0;s:8:"x;O:1:"A";}'),
        'array trailing data'       => $b('a:1:{i:0;i:1;}junk'),
        'array malformed'           => $b('a:2:{i:0;i:1;}'),
        'array int overflow'        => $b('a:1:{i:0;i:99999999999999999999;}'),
        'a then garbage'            => $b('abc'),
        'junk inside base64'        => '  YTox*OntpOjA7aToxO30=  ',
        'missing padding'           => rtrim($b('a:1:{i:0;i:1;}'), '='),
        'url escaped padding'       => urlencode($b('a:1:{i:0;i:1;}')),
        'invalid percent'           => '%zz'.$b('a:0:{}'),
        'percent in raw'            => str_replace('=', '%3D', $b('a:1:{i:0;i:1;}')),
        'space for plus'            => str_replace('+', ' ', ClickthroughHelper::encodeArrayForUrl(['stat' => 'abc0def~>?'])),
        'recursive array'           => $b('a:1:{i:0;a:1:{i:0;i:1;}}'),
    ];
    foreach ($cases as $name => $in) {
        $add($name, $in, true);
        $add($name.' no-urldecode', $in, false);
    }
    out('clickthrough.json', ['encode' => $encode, 'decode' => $decode]);
}

/*
 * ---------------------------------------------------------------------------
 * cipher.json
 * ---------------------------------------------------------------------------
 */

const TEST_SECRET_KEY = '68c7e75470c02cba06dd543431411e0de94e04fdf2b3a2eac05957060edb66d0'; // app/config/config_test.php

function genCipher(): void
{
    mt_srand(31337);
    $keys = [
        'config_test key'  => TEST_SECRET_KEY,
        'uppercase key'    => strtoupper(TEST_SECRET_KEY),
        'empty key'        => '',
        'short key'        => 'abc',
        'odd length key'   => substr(TEST_SECRET_KEY, 0, 63),
        'long key'         => TEST_SECRET_KEY.'00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff',
        'generated key'    => hash('sha256', 'fixture'),
    ];
    $values = [
        'api keys'      => ['client_id' => '1_abc', 'client_secret' => 's3cr3t+/=', 'access_token' => 'tok', 'expires' => 1765400000],
        'string'        => 'hunter2',
        'empty string'  => '',
        'unicode'       => 'pässwörd 🔑',
        'binary'        => "\0\x01\xff\n\t ",
        'int'           => 42,
        'null'          => null,
        'true'          => true,
        'float'         => 0.1,
        'nested'        => ['a' => ['b' => [1, 2, ['c' => 'd']]]],
        'long'          => str_repeat('0123456789abcdef', 40),
        'pem'           => "-----BEGIN PRIVATE KEY-----\nMIIBVQIBADANBgkqhkiG9w0BAQEFAASCAT8wggE7AgEAAkEA\n-----END PRIVATE KEY-----\n",
    ];
    $encrypt = [];
    foreach ($keys as $kname => $key) {
        foreach ($values as $vname => $v) {
            $iv        = random_bytes_seeded(16);
            $helper    = new EncryptionHelper($key);
            $enc       = $helper->encrypt($v, $iv);
            $encrypt[] = ['name' => "$kname / $vname", 'key' => $key, 'iv_b64' => b64($iv), 'desc' => descOf($v), 'out' => $enc]
                + ['decrypted' => outcome(static fn () => $helper->decrypt($enc))];
        }
    }

    $h     = new EncryptionHelper(TEST_SECRET_KEY);
    $iv    = random_bytes_seeded(16);
    $good  = $h->encrypt(['k' => 'v'], $iv);
    [$c, $i] = explode('|', $good);
    $inner = base64_decode($c);
    $raw   = new OpenSSLCipher();
    $msg   = static fn (string $m): string => base64_encode($raw->encrypt($m, TEST_SECRET_KEY, $iv)).'|'.base64_encode($iv);
    $flip  = static function (string $b64, int $at): string {
        $bin = base64_decode($b64);
        $bin[$at] = chr(ord($bin[$at]) ^ 1);

        return base64_encode($bin);
    };
    $decrypt = [
        'good'                     => [TEST_SECRET_KEY, $good],
        'wrong key'                => [hash('sha256', 'other'), $good],
        'uppercase key'            => [strtoupper(TEST_SECRET_KEY), $good],
        'flipped ciphertext bit'   => [TEST_SECRET_KEY, base64_encode($flip($inner, 3)).'|'.$i],
        'flipped last block bit'   => [TEST_SECRET_KEY, base64_encode($flip($inner, strlen(base64_decode($inner)) - 1)).'|'.$i],
        'flipped iv bit'           => [TEST_SECRET_KEY, $c.'|'.$flip($i, 0)],
        'short iv'                 => [TEST_SECRET_KEY, $c.'|'.base64_encode(substr($iv, 0, 15))],
        'long iv'                  => [TEST_SECRET_KEY, $c.'|'.base64_encode($iv.'x')],
        'empty ciphertext'         => [TEST_SECRET_KEY, '|'.$i],
        'truncated ciphertext'     => [TEST_SECRET_KEY, base64_encode(substr($inner, 0, 24)).'|'.$i],
        'junk in outer base64'     => [TEST_SECRET_KEY, ' '.substr($c, 0, 8).'*!'.substr($c, 8).'== |'.$i],
        'no outer padding'         => [TEST_SECRET_KEY, rtrim($c, '=').'|'.rtrim($i, '=')],
        'inner base64 no padding'  => [TEST_SECRET_KEY, base64_encode(rtrim($inner, '=')).'|'.$i],
        'inner base64 newline'     => [TEST_SECRET_KEY, base64_encode($inner."\n").'|'.$i],
        'extra pipe part'          => [TEST_SECRET_KEY, $good.'|junk'],
        'plaintext b:0'            => [TEST_SECRET_KEY, $msg('b:0;')],
        'plaintext with object'    => [TEST_SECRET_KEY, $msg('a:1:{i:0;O:8:"stdClass":0:{}}')],
        'plaintext C object'       => [TEST_SECRET_KEY, $msg('a:1:{i:0;C:3:"Foo":0:{}}')],
        'plaintext invalid'        => [TEST_SECRET_KEY, $msg('a:1:{')],
        'plaintext trailing data'  => [TEST_SECRET_KEY, $msg('i:5;junk')],
        'plaintext leading space'  => [TEST_SECRET_KEY, $msg(' i:5;')],
        'plaintext trailing space' => [TEST_SECRET_KEY, $msg('i:5; ')],
        'plaintext empty'          => [TEST_SECRET_KEY, $msg('')],
    ];
    $dec = [];
    foreach ($decrypt as $name => [$key, $data]) {
        // EncryptionHelper returns false both when the cipher fails and for the
        // plaintext "b:0;"; cipher_failed tells the two apart.
        $parts = explode('|', $data);
        $failed = !outcome(static fn () => $raw->decrypt(base64_decode($parts[0]), $key, base64_decode($parts[1])))['ok'];
        $dec[] = ['name' => $name, 'key' => $key, 'data' => $data, 'cipher_failed' => $failed]
            + outcome(static fn () => (new EncryptionHelper($key))->decrypt($data));
    }

    // OpenSSLCipher on raw messages, including ones trim() breaks.
    $openssl = [];
    foreach (['', 'x', ' leading', "trailing \n", "\0nul", 'short', str_repeat('y', 100)] as $m) {
        foreach ([TEST_SECRET_KEY, ''] as $key) {
            $iv        = random_bytes_seeded(16);
            $enc       = $raw->encrypt($m, $key, $iv);
            $r         = outcome(static fn () => $raw->decrypt($enc, $key, $iv));
            $openssl[] = ['msg_b64' => b64($m), 'key' => $key, 'iv_b64' => b64($iv), 'out' => $enc, 'ok' => $r['ok'],
                'error' => $r['error'] ?? null, 'decrypted_b64' => $r['ok'] ? b64($raw->decrypt($enc, $key, $iv)) : null];
        }
    }
    out('cipher.json', ['encrypt' => $encrypt, 'decrypt' => $dec, 'openssl' => $openssl]);
}

/*
 * ---------------------------------------------------------------------------
 * phpfn.json: urlencode, urldecode, base64_decode, trim, pack('H*')
 * ---------------------------------------------------------------------------
 */

function genPhpfn(): void
{
    mt_srand(777);
    $all = '';
    for ($i = 0; $i < 256; ++$i) {
        $all .= chr($i);
    }
    $ins = [$all, '', 'a b~c-_.*+/=!\'()', '%', '%4', '%zz', '%4g', '%41%4a%4A+%2b%2B', 'a%', '%%41', '++', '%E2%9C%93',
        'Y=Q=', 'YQ==YQ==', '=YQ==', 'YQ===', '-_', 'Y', 'YW', 'YWJ', " Y W J j\n", '*YWJj*', "\0YQ", "YWJj\xff",
        " \t\n\r\0\x0B\x0Cx\x0C\x0B\0\r\n\t ", "\x0B\x0B", "\0"];
    for ($i = 0; $i < 300; ++$i) {
        $s = '';
        for ($n = mt_rand(0, 24); $n > 0; --$n) {
            $s .= chr(mt_rand(0, 1) ? mt_rand(32, 126) : mt_rand(0, 255));
        }
        $ins[] = $s;
    }
    $out = ['urlencode' => [], 'urldecode' => [], 'base64_decode' => [], 'trim' => [], 'pack_h' => []];
    foreach ($ins as $s) {
        $out['urlencode'][]     = [b64($s), urlencode($s)];
        $out['urldecode'][]     = [b64($s), b64(urldecode($s))];
        $out['base64_decode'][] = [b64($s), b64(base64_decode($s))];
        $out['trim'][]          = [b64($s), b64(trim($s))];
    }
    foreach (['', 'abc', 'ABCDEF', 'zz12', '0', 'g', '68c7e75470c02cba06dd543431411e0de94e04fdf2b3a2eac05957060edb66d0', 'xyz9', '12 34'] as $h) {
        $warned = false;
        set_error_handler(static function () use (&$warned): bool {
            $warned = true;

            return true;
        });
        try {
            $p = pack('H*', $h);
        } finally {
            restore_error_handler();
        }
        $out['pack_h'][] = ['in' => $h, 'hex' => bin2hex($p), 'ok' => !$warned];
    }
    out('phpfn.json', $out);
}

/*
 * ---------------------------------------------------------------------------
 * doctrinearray.json
 * ---------------------------------------------------------------------------
 */

/**
 * True when $in names a class that this PHP process has loaded. ArrayType
 * unserializes with all classes allowed, so such input builds a real object
 * (or throws), which a Go port without PHP classes cannot copy.
 */
function namesLoadedClass(string $in): bool
{
    preg_match_all('/[OC]:[+]?\d+:"([^"]*)"/', $in, $m);
    foreach ($m[1] as $c) {
        if ('' !== $c && (class_exists($c, false) || interface_exists($c, false) || enum_exists($c, false))) {
            return true;
        }
    }

    return false;
}

/** One ArrayType::convertToPHPValue() case, or null when Go cannot copy it. */
function arrayTypeCase(?string $in): ?array
{
    if (null !== $in && namesLoadedClass($in)) {
        return null;
    }
    $r    = (new ArrayType())->convertToPHPValue($in);
    $case = null === $in ? ['null' => true] : ['in_b64' => b64($in)];
    $d = descOf($r);
    // json_encode() has a depth limit of 512; such values are compared by reser_b64 only.
    if (false !== json_encode($d, 0, 500)) {
        $case['desc'] = $d;
    }
    if (is_array($r)) {
        $case['reser_b64'] = b64(serialize($r));
    }

    return $case;
}

function arrayTypeInputs(): array
{
    $ins = ['', ' ', 'b:0;', 'b:1;', 'N;', 'i:5;', 's:1:"x";', 'd:0.5;', 'a:0:{}', 'a:1:{i:0;i:1;}', 'a:1:{i:0;i:1;}x',
        'a:1:{i:0;i:1;} ', "a:1:{i:0;i:1;}\0", 'garbage', 'a:1:{i:0;i:99999999999999999999;}', 'a:1:{i:0;C:1:"Q":0:{}}',
        'a:1:{i:0;O:1:"Q":0:{}}', "a:1:{i:0;O:1:\"Q\":1:{s:4:\"\0*\0p\";i:1;}}", "a:2:{i:0;O:1:\"Q\":1:{s:4:\"\0Q\0p\";i:1;}i:1;i:2;}",
        "a:1:{s:1:\"k\";a:1:{i:0;O:1:\"Q\":1:{s:4:\"\0*\0p\";i:1;}}}", 'O:1:"Q":0:{}', 'O:8:"stdClass":1:{s:1:"a";i:1;}',
        'a:1:{i:0;O:8:"stdClass":1:{s:1:"a";i:1;}}', 'a:2:{i:0;O:1:"Q":0:{}i:1;r:2;}', 'a:2:{i:0;a:1:{i:0;i:1;}i:1;R:2;}',
        'a:1:{s:3:"' . "\xff\xfe\x00" . '";s:0:"";}', 'E:3:"A:B";', 'a:1:{i:0;E:3:"A:B";}',
        str_repeat('a:1:{i:0;', 4096).'i:1;'.str_repeat('}', 4096), str_repeat('a:1:{i:0;', 4097).'i:1;'.str_repeat('}', 4097),
    ];
    foreach (serializeValues() as $v) {
        $ins[] = serialize($v);
    }
    foreach (unserializeInputs() as $in) {
        $ins[] = $in;
    }

    return $ins;
}

function genDoctrineArray(): void
{
    $toDB = [];
    foreach (serializeValues() + [
        'array with NUL in a string' => ['token' => "a\0b"],
        'array with NUL in a key'    => ["k\0" => 1],
        'string'                     => 'a:0:{}',
        'int'                        => 0,
    ] as $name => $v) {
        $toDB[] = ['name' => $name, 'desc' => descOf($v)] + (static function () use ($v): array {
            try {
                return ['ok' => true, 'out_b64' => b64((new ArrayType())->convertToDatabaseValue($v))];
            } catch (Throwable $e) {
                return ['ok' => false, 'error' => $e::class];
            }
        })();
    }
    $toPHP = [arrayTypeCase(null)];
    $seen  = [];
    foreach (arrayTypeInputs() as $in) {
        if (!isset($seen[$in]) && null !== ($c = arrayTypeCase($in))) {
            $seen[$in] = true;
            $toPHP[]   = $c;
        }
    }
    out('doctrinearray.json', [
        'to_db'     => $toDB,
        'to_php'    => $toPHP,
        'mutations' => mutations(arrayTypeInputs(), 4000, arrayTypeCase(...)),
    ]);
}

$only = $argv[1] ?? 'all';
foreach (['phpfn' => 'genPhpfn', 'serialize' => 'genSerialize', 'clickthrough' => 'genClickthrough', 'cipher' => 'genCipher', 'doctrinearray' => 'genDoctrineArray'] as $name => $fn) {
    if ('all' === $only || $only === $name) {
        $fn();
    }
}
