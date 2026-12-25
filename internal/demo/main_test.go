package main

import "testing"

func TestOrder(t *testing.T) {
	now := analyze("../../sample/order.go")
	old := analyze("../../sample/order.go.base")
	flow := now.Flows["CreateOrder"]
	if len(now.Flows) != 4 || !flow[0].Neg || flow[0].Branch[0].Name != "用户无效" {
		t.Fatal("missing early return")
	}
	if flow[2].Name != "HasCoupon" || flow[2].Branch[0].Name != "ApplyCoupon" || old.Flows["CreateOrder"][2].Name != "LockStock" {
		t.Fatal("wrong coupon branch")
	}
}
