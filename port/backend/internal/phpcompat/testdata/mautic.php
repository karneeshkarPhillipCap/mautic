<?php

/*
 * Copies of the Mautic code that the Go phpcompat packages reproduce, so
 * gen.php and verify.php run on a host PHP without vendor/.
 *
 * Each class is a copy of the file named above it, with only the
 * framework dependencies removed (CoreParametersHelper, Doctrine's
 * AbstractPlatform). Keep each copy in sync with its source file.
 */

declare(strict_types=1);

namespace PhpCompatFixture;

final class InvalidDecodedStringException extends \InvalidArgumentException
{
    public function __construct(string $string = '', int $code = 0, ?\Throwable $previous = null)
    {
        parent::__construct(sprintf('The string %s is not a serialized array', $string), $code, $previous);
    }
}

final class InvalidDecryptionException extends \Exception
{
}

final class ConversionException extends \Exception
{
}

/** app/bundles/CoreBundle/Helper/Serializer.php */
final class Serializer
{
    public static function decode(string $serializedString, array $options = ['allowed_classes' => false]): mixed
    {
        if (1 === preg_match('/(^|;|{|})O:\+?[0-9]+:"/', $serializedString)) {
            throw new \InvalidArgumentException(sprintf('The string %s contains an object.', $serializedString));
        }

        $result = @unserialize($serializedString, $options);

        if (false === $result && 'b:0;' !== $serializedString) {
            throw new \ErrorException('The serialized string is invalid: '.$serializedString);
        }

        return $result;
    }
}

/** app/bundles/CoreBundle/Helper/ClickthroughHelper.php */
final class ClickthroughHelper
{
    public static function encodeArrayForUrl(array $array): string
    {
        return urlencode(base64_encode(serialize($array)));
    }

    public static function decodeArrayFromUrl(string $string, bool $urlDecode = true): array
    {
        $raw     = $urlDecode ? urldecode($string) : $string;
        $decoded = base64_decode($raw);

        if (empty($decoded)) {
            return [];
        }

        if (0 !== stripos($decoded, 'a')) {
            throw new InvalidDecodedStringException($decoded);
        }

        try {
            $result = Serializer::decode($decoded);

            if (!is_array($result)) {
                throw new InvalidDecodedStringException($decoded);
            }
        } catch (\Throwable $e) {
            if (!$e instanceof InvalidDecodedStringException) {
                throw new InvalidDecodedStringException($decoded, 0, $e);
            }

            throw $e;
        }

        return $result;
    }
}

/*
 * app/bundles/CoreBundle/Security/Cryptography/Cipher/Symmetric/OpenSSLCipher.php
 * (that file has no strict_types; the calls below pass only strings, so the
 * strict mode of this file does not change the result).
 */
final class OpenSSLCipher
{
    private string $cipher = 'AES-256-CBC';

    public function encrypt($secretMessage, $key, $randomInitVector): string|bool
    {
        $key  = pack('H*', $key);
        $data = $secretMessage.$this->getHash($secretMessage, $this->getHashKey($key));

        return openssl_encrypt($data, $this->cipher, $key, $options = 0, $randomInitVector);
    }

    public function decrypt($encryptedMessage, $key, $originalInitVector): string
    {
        if (strlen($originalInitVector) !== $this->getInitVectorSize()) {
            throw new InvalidDecryptionException();
        }
        $key           = pack('H*', $key);
        $decrypted     = trim((string) openssl_decrypt($encryptedMessage, $this->cipher, $key, $options = 0, $originalInitVector));
        $sha256Length  = 64;
        $secretMessage = substr($decrypted, 0, -$sha256Length);
        $originalHash  = substr($decrypted, -$sha256Length);
        $newHash       = $this->getHash($secretMessage, $this->getHashKey($key));
        if (!hash_equals($originalHash, $newHash)) {
            throw new InvalidDecryptionException();
        }

        return $secretMessage;
    }

    public function getRandomInitVector(): string
    {
        return openssl_random_pseudo_bytes($this->getInitVectorSize());
    }

    private function getInitVectorSize(): int|bool
    {
        return openssl_cipher_iv_length($this->cipher);
    }

    private function getHash(string $data, string $key): string
    {
        return hash_hmac('sha256', $data, $key);
    }

    private function getHashKey(string $binaryKey): string
    {
        $hexKey = bin2hex($binaryKey);

        return substr($hexKey, -32);
    }
}

/**
 * app/bundles/CoreBundle/Helper/EncryptionHelper.php with OpenSSLCipher as
 * the only cipher, as app/bundles/CoreBundle/Config/services.php wires it.
 * The fixed IV parameter exists only so fixtures are stable.
 */
final class EncryptionHelper
{
    public function __construct(private string $key, private OpenSSLCipher $cipher = new OpenSSLCipher())
    {
    }

    public function encrypt(mixed $data, ?string $initVector = null): string
    {
        $initVector ??= $this->cipher->getRandomInitVector();
        $encrypted    = $this->cipher->encrypt(serialize($data), $this->key, $initVector);

        return base64_encode($encrypted).'|'.base64_encode($initVector);
    }

    public function decrypt(string $data, bool $mainDecryptOnly = false): mixed
    {
        $encryptData      = explode('|', $data);
        $encryptedMessage = base64_decode($encryptData[0]);
        $initVector       = base64_decode($encryptData[1]);
        try {
            return Serializer::decode($this->cipher->decrypt($encryptedMessage, $this->key, $initVector));
        } catch (InvalidDecryptionException) {
        }

        return false;
    }
}

/** app/bundles/CoreBundle/Doctrine/Type/ArrayType.php (platform argument dropped) */
final class ArrayType
{
    public function convertToDatabaseValue(mixed $value): string
    {
        if (!is_array($value)) {
            return (null === $value) ? 'N;' : 'a:0:{}';
        }

        $serialized = serialize($value);

        if (str_contains($serialized, chr(0))) {
            $serialized = str_replace("\0", '__NULL_BYTE__', $serialized);
            throw new ConversionException('Serialized array includes null-byte. This cannot be saved as a text. Please check if you not provided object with protected or private members. Serialized Array: '.$serialized);
        }

        return $serialized;
    }

    public function convertToPHPValue(mixed $value): mixed
    {
        try {
            $value = $this->unserializeValue($value);

            if (!is_array($value) || (1 > count($value))) {
                return $value;
            }

            foreach ($value as $key => $element) {
                if (!is_object($element)) {
                    continue;
                }

                $reflectionObject     = new \ReflectionObject($element);
                $reflectionProperties = $reflectionObject->getProperties(\ReflectionProperty::IS_PROTECTED | \ReflectionProperty::IS_PRIVATE);

                if (0 < count($reflectionProperties)) {
                    unset($value[$key]);
                }
            }

            return $value;
        } catch (ConversionException|\ErrorException) {
            return [];
        }
    }

    private function unserializeValue(mixed $value): mixed
    {
        if (null === $value) {
            return null;
        }

        $value = is_resource($value) ? stream_get_contents($value) : $value;

        set_error_handler(static function (int $code, string $message): bool {
            if (E_DEPRECATED === $code || E_USER_DEPRECATED === $code) {
                return false;
            }

            throw new ConversionException('Could not convert database value to PHP array: '.$message);
        });

        try {
            return unserialize((string) $value);
        } finally {
            restore_error_handler();
        }
    }
}
