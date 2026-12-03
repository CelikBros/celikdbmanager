package mariadb

import "github.com/CelikBros/celikdbmanager/internal/engine"

func (Driver) Texts() engine.Texts {
	return engine.Texts{
		"en": {
			"mariadb.level.database":   "Database",
			"mariadb.form.via":         "Connect through",
			"mariadb.form.via.network": "The network",
			"mariadb.form.via.socket":  "A socket on this machine",
			"mariadb.form.host":        "Host",
			"mariadb.form.port":        "Port",
			"mariadb.form.socket":      "Socket file",
			"mariadb.form.socket.help": "The file the server listens on, as its socket setting names it.",
			"mariadb.form.tls":         "Protection of the connection",
			"mariadb.form.tls.help":    "Choose \"encrypted\" only for a server whose certificate you cannot have checked, and \"not protected\" only on a network you trust.",
			"mariadb.form.tls.verify":  "Encrypted, and the server's certificate is checked",
			"mariadb.form.tls.encrypt": "Encrypted, the certificate is not checked",
			"mariadb.form.tls.off":     "Not protected",
			"mariadb.form.user":        "User name",
			"mariadb.form.password":    "Password",
		},
		"tr": {
			"mariadb.level.database":   "Veritabanı",
			"mariadb.form.via":         "Bağlantı yolu",
			"mariadb.form.via.network": "Ağ üzerinden",
			"mariadb.form.via.socket":  "Bu makinedeki soket üzerinden",
			"mariadb.form.host":        "Sunucu",
			"mariadb.form.port":        "Port",
			"mariadb.form.socket":      "Soket dosyası",
			"mariadb.form.socket.help": "Sunucunun dinlediği dosya; sunucu ayarlarında socket olarak geçer.",
			"mariadb.form.tls":         "Bağlantının korunması",
			"mariadb.form.tls.help":    "\"Şifreli\" seçeneğini yalnızca sertifikası denetlenemeyen bir sunucu için, \"korumasız\" seçeneğini yalnızca güvendiğiniz bir ağda seçin.",
			"mariadb.form.tls.verify":  "Şifreli, sunucunun sertifikası denetlenir",
			"mariadb.form.tls.encrypt": "Şifreli, sertifika denetlenmez",
			"mariadb.form.tls.off":     "Korumasız",
			"mariadb.form.user":        "Kullanıcı adı",
			"mariadb.form.password":    "Parola",
		},
	}
}
