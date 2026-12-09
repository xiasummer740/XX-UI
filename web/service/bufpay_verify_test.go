package service

import (
	"crypto/md5"
	"encoding/hex"
	"strings"
	"testing"
)

// 测试用固定值，模拟一笔真实订单回调。
const (
	testSecret   = "s3cr3t-from-bufpay"
	testAoid     = "20261129000000123456"
	testOrderId  = "xxui-13"
	testOrderUid = "123456789"
	testPrice    = "20.00"
	testPayPrice = "20.00"
)

// rawMD5 复刻攻击者视角：只拼公开字段、不掺 secret。
func rawMD5(parts ...string) string {
	sum := md5.Sum([]byte(strings.Join(parts, "")))
	return hex.EncodeToString(sum[:])
}

// TestVerifyNotifyRejectsNoSecretSignature 是 P0-1 的回归测试。
//
// 曾经的实现里有一个候选签名不带 secret，等于 md5(公开字段)。
// aoid / order_id / order_uid / price / pay_price 全部是公开或可枚举的
// （订单号是 xxui-<自增id>），所以任何人都能算出「合法」签名白拿开通。
// 这条测试一旦红，说明那个候选又被加回来了。
func TestVerifyNotifyRejectsNoSecretSignature(t *testing.T) {
	svc := &BufPayService{}

	forged := rawMD5(testAoid, testOrderId, testOrderUid, testPrice, testPayPrice)
	if got := svc.VerifyNotify(testSecret, testAoid, testOrderId, testOrderUid, testPrice, testPayPrice, forged); got {
		t.Fatalf("不带 secret 的签名被接受（sign=%s），验签可被任何人伪造", forged)
	}

	// 金额归一化后的变体也不能被接受（旧实现会对每个金额变体都试一遍无密钥候选）。
	for _, p := range []string{"20", "20.0"} {
		if got := svc.VerifyNotify(testSecret, testAoid, testOrderId, testOrderUid, p, testPayPrice, rawMD5(testAoid, testOrderId, testOrderUid, p, testPayPrice)); got {
			t.Fatalf("金额变体 %q 的无密钥签名被接受", p)
		}
	}
}

// TestVerifyNotifyAcceptsRealSignature 保证修完之后正规回调还能过。
func TestVerifyNotifyAcceptsRealSignature(t *testing.T) {
	svc := &BufPayService{}
	real := svc.sign(testAoid, testOrderId, testOrderUid, testPrice, testPayPrice, testSecret)
	if !svc.VerifyNotify(testSecret, testAoid, testOrderId, testOrderUid, testPrice, testPayPrice, real) {
		t.Fatalf("带 secret 的规范签名被拒绝（sign=%s）", real)
	}

	// 文档里的几种常见写法变体也得继续放行，否则会误伤真实回调。
	variants := []string{
		svc.sign(testOrderId, testOrderUid, testPrice, testPayPrice, testSecret),
		svc.sign(testAoid, testOrderId, testOrderUid, testPayPrice, testSecret),
		svc.sign(testAoid, testOrderUid, testPrice, testPayPrice, testSecret),
	}
	for i, v := range variants {
		if !svc.VerifyNotify(testSecret, testAoid, testOrderId, testOrderUid, testPrice, testPayPrice, v) {
			t.Fatalf("带 secret 的候选写法 #%d 被拒绝（sign=%s）", i+1, v)
		}
	}
}

// TestVerifyNotifyRejectsWrongSecret 用错 secret 必须失败。
func TestVerifyNotifyRejectsWrongSecret(t *testing.T) {
	svc := &BufPayService{}
	real := svc.sign(testAoid, testOrderId, testOrderUid, testPrice, testPayPrice, testSecret)
	if svc.VerifyNotify("wrong-secret", testAoid, testOrderId, testOrderUid, testPrice, testPayPrice, real) {
		t.Fatal("用错误 secret 校验通过了")
	}
}

// TestVerifyNotifyRejectsEmptySecret 空 secret 必须直接拒绝，不能退化成无密钥校验。
func TestVerifyNotifyRejectsEmptySecret(t *testing.T) {
	svc := &BufPayService{}
	sign := rawMD5(testAoid, testOrderId, testOrderUid, testPrice, testPayPrice)
	if svc.VerifyNotify("", testAoid, testOrderId, testOrderUid, testPrice, testPayPrice, sign) {
		t.Fatal("secret 为空时仍然返回 true")
	}
}
