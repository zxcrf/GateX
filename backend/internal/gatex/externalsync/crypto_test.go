//go:build unit

package externalsync

import (
	"crypto/rand"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/require"
)

func genAESKeyB64(t *testing.T) (string, []byte) {
	t.Helper()
	raw := make([]byte, aes256KeySize)
	_, err := rand.Read(raw)
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(raw), raw
}

func TestKeyCipherRoundTripAndRotation(t *testing.T) {
	newKeyB64, _ := genAESKeyB64(t)
	oldKeyB64, _ := genAESKeyB64(t)
	plain := "sk-upstream-9f8e7d6c5b4a3210fedcba98"

	encNew, err := Encrypt(newKeyB64, plain)
	require.NoError(t, err)
	encNew2, err := Encrypt(newKeyB64, plain)
	require.NoError(t, err)
	require.NotEqual(t, encNew, encNew2, "fresh random IV must yield distinct ciphertexts")

	encOld, err := Encrypt(oldKeyB64, plain)
	require.NoError(t, err)

	cipher, err := NewKeyCipher([]string{newKeyB64, oldKeyB64})
	require.NoError(t, err)

	gotNew, err := cipher.Decrypt(encNew)
	require.NoError(t, err)
	require.Equal(t, plain, gotNew)

	gotOld, err := cipher.Decrypt(encOld)
	require.NoError(t, err)
	require.Equal(t, plain, gotOld)
}

func TestKeyCipherRejectsInvalidEnvelopesWithoutLeakingSecrets(t *testing.T) {
	keyB64, rawKey := genAESKeyB64(t)
	otherB64, _ := genAESKeyB64(t)
	cipher, err := NewKeyCipher([]string{keyB64})
	require.NoError(t, err)

	plain := "sk-secret-key-value-1234567890"
	validEnc, err := Encrypt(keyB64, plain)
	require.NoError(t, err)

	wrongKeyEnc, err := Encrypt(otherB64, plain)
	require.NoError(t, err)

	wrongAADEnc, err := EncryptWithAAD(rawKey, plain, []byte("wrong-aad"))
	require.NoError(t, err)

	nonUTF8Enc, err := EncryptWithAAD(rawKey, string([]byte{0xff, 0xfe, 0xfd}), []byte(EncryptedKeyAAD))
	require.NoError(t, err)

	tamperedRaw, err := base64.StdEncoding.DecodeString(validEnc[len(EncryptedKeyPrefix):])
	require.NoError(t, err)
	tamperedRaw[len(tamperedRaw)-1] ^= 0xff
	tamperedEnc := EncryptedKeyPrefix + base64.StdEncoding.EncodeToString(tamperedRaw)

	truncatedEnc := EncryptedKeyPrefix + base64.StdEncoding.EncodeToString([]byte{1, 2, 3, 4})

	cases := []struct {
		name  string
		input string
	}{
		{"plaintext without prefix", plain},
		{"empty payload", EncryptedKeyPrefix},
		{"wrong version prefix", "enc:v2:" + validEnc[len(EncryptedKeyPrefix):]},
		{"invalid base64", EncryptedKeyPrefix + "!!!not-base64!!!"},
		{"truncated payload", truncatedEnc},
		{"tampered tag", tamperedEnc},
		{"wrong key", wrongKeyEnc},
		{"wrong aad", wrongAADEnc},
		{"non-utf8 plaintext", nonUTF8Enc},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, derr := cipher.Decrypt(tc.input)
			require.ErrorIs(t, derr, ErrKeyDecryptFailed)
			require.NotContains(t, derr.Error(), plain)
			require.NotContains(t, derr.Error(), tc.input)
		})
	}
}

func TestNewKeyCipherValidation(t *testing.T) {
	_, err := NewKeyCipher(nil)
	require.Error(t, err)

	_, err = NewKeyCipher([]string{""})
	require.Error(t, err)

	_, err = NewKeyCipher([]string{"not-base64!!!"})
	require.Error(t, err)

	short := base64.StdEncoding.EncodeToString(make([]byte, 16))
	_, err = NewKeyCipher([]string{short})
	require.Error(t, err)
}

func TestMaskAndValidatePlainKey(t *testing.T) {
	require.Equal(t, "****", MaskKey("12345678"))
	require.Equal(t, "sk-u…ba98", MaskKey("sk-upstream-9f8e7d6c5b4a3210fedcba98"))

	require.True(t, ValidPlainAPIKey("sk-abc_123.XYZ-99"))
	require.False(t, ValidPlainAPIKey("short-15-chars!"))
	require.False(t, ValidPlainAPIKey("has space 1234567890"))
	require.False(t, ValidPlainAPIKey(string(make([]byte, 129))))
}
