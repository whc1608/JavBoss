// Package reviews fetches JavDB short reviews through the signed JavDB app
// device API and caches each page in SQLite.
package reviews

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
)

// Protocol constants of the JavDB Android app (1.9.44), shared with the
// laosiji userscript. The hex strings are raw bytes, not digests.
const (
	appBaseURL         = "https://jdforrepam.com"
	appKey             = "zgderkluz0"
	appHexKey          = "5307070e02520e03530e530e04530200005355550052000f050402000453535753065350000e0300500703040e0e040404040502520706015407500e07045400"
	appHexSecret       = "396d6d6468386469396439646e39686a6a393f3f6a386a656f6e686a6e39393d396c393a6a64696a3a6d696e64646e6e6e6e6f68386d6c6b3e6d3a646d6e3e6a"
	appNonceAlphabet   = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	appNonceLength     = 24
	deviceRegisterPath = "/api/v2/devices"
	// deviceRegisterBody must stay byte-identical to the app's JSON.stringify output.
	deviceRegisterBody = `{"platform":"android","app_version":"official","app_version_number":"1.9.44"}`
)

var (
	appKeyBytes    = mustDecodeHex(appHexKey)
	appSecretBytes = mustDecodeHex(appHexSecret)
)

func mustDecodeHex(value string) []byte {
	decoded, err := hex.DecodeString(value)
	if err != nil {
		panic("reviews: invalid protocol constant: " + err.Error())
	}
	return decoded
}

// sha256Hex returns the lowercase hex SHA-256 digest of data.
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// newNonce returns 24 random characters from the app's alphabet.
func newNonce() string {
	var raw [appNonceLength]byte
	// crypto/rand.Read never fails on supported platforms.
	_, _ = rand.Read(raw[:])
	nonce := make([]byte, appNonceLength)
	for index, value := range raw {
		nonce[index] = appNonceAlphabet[int(value)%len(appNonceAlphabet)]
	}
	return string(nonce)
}

// appV2Signature signs a message with the app-wide key pair:
// hex(sha256(secret || sha256(key || msg))).
func appV2Signature(msg string) string {
	inner := sha256.New()
	inner.Write(appKeyBytes)
	inner.Write([]byte(msg))
	innerSum := inner.Sum(nil)

	outer := sha256.New()
	outer.Write(appSecretBytes)
	outer.Write(innerSum)
	return hex.EncodeToString(outer.Sum(nil))
}

// signDeviceRegistration signs the device registration request with the app key.
func signDeviceRegistration(body string, ts int64, nonce string) string {
	msg := strings.Join([]string{
		"JD2", http.MethodPost, deviceRegisterPath, "",
		sha256Hex([]byte(body)), strconv.FormatInt(ts, 10), nonce, appKey,
	}, "\n")
	return appV2Signature(msg)
}

// signDeviceRequest signs an app API request with a registered device secret.
// rawQuery is the encoded query string without the leading question mark.
func signDeviceRequest(deviceSecret, method, path, rawQuery, bodyHash string, ts int64, nonce, deviceID string) string {
	msg := strings.Join([]string{
		"JD2", method, path, rawQuery, bodyHash, strconv.FormatInt(ts, 10), nonce, deviceID,
	}, "\n")
	mac := hmac.New(sha256.New, []byte(deviceSecret))
	mac.Write([]byte(msg))
	return hex.EncodeToString(mac.Sum(nil))
}
