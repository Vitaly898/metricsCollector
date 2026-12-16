package middleware

import (
	"net"
	"net/http"
)

// TrustedSubnetMiddleware проверяет единственный IP в X-Real-IP по CIDR trustedSubnet.
// Пустая подсеть отключает проверку. Отсутствующий, некорректный или чужой IP
// приводит к HTTP 403 без вызова next. Некорректный CIDR запрещает все запросы.
func TrustedSubnetMiddleware(trustedSubnet string) func(http.Handler) http.Handler {
	_, subnet, err := net.ParseCIDR(trustedSubnet)
	return func(next http.Handler) http.Handler {
		if trustedSubnet == "" {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			values := r.Header.Values("X-Real-IP")
			if err != nil || len(values) != 1 || !subnet.Contains(net.ParseIP(values[0])) {
				http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
