package commerce

type Services interface {
	ValidateUser() bool
	CalculateTotal()
	HasCoupon() bool
	ApplyCoupon()
	LockStock() bool
	SaveOrder()
	PublishEvent()
	IsPaid() bool
	Refund()
	ReleaseStock()
	Cancel()
	LoadOrder()
	Authorize() bool
	Charge()
	Confirm()
	HasStock() bool
	Deduct()
}

func CreateOrder(s Services) string {
	if !s.ValidateUser() {
		return "用户无效"
	}
	s.CalculateTotal()
	if s.HasCoupon() {
		s.ApplyCoupon()
	}
	if !s.LockStock() {
		return "库存不足"
	}
	s.SaveOrder()
	s.PublishEvent()
	return "订单创建成功"
}

func CancelOrder(s Services) string {
	s.LoadOrder()
	if s.IsPaid() {
		s.Refund()
	}
	s.ReleaseStock()
	s.Cancel()
	return "订单已取消"
}

func PayOrder(s Services) string {
	s.LoadOrder()
	if !s.Authorize() {
		return "支付授权失败"
	}
	s.Charge()
	s.Confirm()
	return "支付成功"
}

func DeductStock(s Services) string {
	if !s.HasStock() {
		return "库存不足"
	}
	s.Deduct()
	s.PublishEvent()
	return "扣减成功"
}
