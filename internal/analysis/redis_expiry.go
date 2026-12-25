package analysis

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math/big"
	"time"
)

func expiryArg(op string, args []ast.Expr) ast.Expr {
	switch op {
	case "SET", "SETNX", "SETXX", "SETEX":
		if len(args) > 2 {
			return args[2]
		}
	case "EXPIRE", "PEXPIRE", "EXPIREAT", "PEXPIREAT", "GETEX":
		if len(args) > 1 {
			return args[1]
		}
	}
	return nil
}
func (s redisScope) expiry(e ast.Expr, d int) string {
	if d < 16 {
		if next, val := s.resolve(e); val != nil {
			return next.expiry(val, d+1)
		}
	}
	return s.m.src.text(e)
}
func durationValue(e ast.Expr) *big.Int {
	switch x := e.(type) {
	case *ast.ParenExpr:
		return durationValue(x.X)
	case *ast.SelectorExpr:
		if ident(x.X) == "time" {
			if unit, err := time.ParseDuration("1" + map[string]string{"Hour": "h", "Minute": "m", "Second": "s", "Millisecond": "ms", "Microsecond": "us", "Nanosecond": "ns"}[x.Sel.Name]); err == nil {
				return big.NewInt(int64(unit))
			}
		}
	case *ast.BasicLit:
		if x.Kind == token.INT {
			n, _ := new(big.Int).SetString(x.Value, 0)
			return n
		}
	case *ast.BinaryExpr:
		a, b := durationValue(x.X), durationValue(x.Y)
		if a == nil || b == nil {
			return nil
		}
		switch x.Op {
		case token.MUL:
			return a.Mul(a, b)
		case token.ADD:
			return a.Add(a, b)
		case token.SUB:
			return a.Sub(a, b)
		case token.QUO:
			if b.Sign() != 0 {
				return a.Quo(a, b)
			}
		}
	}
	return nil
}
func expiryLabel(op, raw string) string {
	switch op {
	case "DEL", "UNLINK", "GETDEL":
		return "删除键"
	case "PERSIST", "MSET", "MSETNX", "GETSET":
		return "写入后不过期"
	case "EXPIREAT", "PEXPIREAT":
		return "指定到期时刻"
	}
	if raw == "" {
		switch op {
		case "SET", "SETNX", "SETXX", "SETEX":
			return "未指定过期参数"
		}
		return "不修改过期时间"
	}
	e, err := parser.ParseExpr(raw)
	if err == nil {
		if n := durationValue(e); n != nil && n.IsInt64() {
			v := time.Duration(n.Int64())
			if v == 0 {
				switch op {
				case "EXPIRE", "PEXPIRE":
					return "立即过期"
				case "SET", "SETNX", "SETXX", "GETEX":
					return "不过期"
				}
			}
			if v > 0 && hasDurationUnit(e) {
				for _, u := range []struct {
					d    time.Duration
					name string
				}{{24 * time.Hour, "天"}, {time.Hour, "小时"}, {time.Minute, "分钟"}, {time.Second, "秒"}, {time.Millisecond, "毫秒"}} {
					if v%u.d == 0 {
						return fmt.Sprintf("%d %s", v/u.d, u.name)
					}
				}
				return v.String()
			}
		}
	}
	return "过期时间由运行时或客户端决定"
}
func hasDurationUnit(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if _, ok := n.(*ast.SelectorExpr); ok {
			found = true
		}
		return true
	})
	return found
}
