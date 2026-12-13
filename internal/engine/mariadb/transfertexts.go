package mariadb

import "github.com/CelikBros/celikdbmanager/internal/engine"

// transferTexts are the texts of export and import, in every language.
var transferTexts = engine.Texts{
	"en": {
		"mariadb.transfer.drop_first":          "Drop each table and view first",
		"mariadb.transfer.drop_first.help":     "The file drops each table and view, where it exists, before it makes it again, for an import into a database that holds them.",
		"mariadb.transfer.routines":            "Stored procedures and functions",
		"mariadb.transfer.routines.help":       "The file makes the database's stored procedures and functions as well.",
		"mariadb.transfer.events":              "Scheduled events",
		"mariadb.transfer.events.help":         "The file makes the database's scheduled events as well. They run on their schedule in the database the file is imported into.",
		"mariadb.transfer.fix_client":          "Install the MariaDB client programs (mariadb-dump and mariadb) from the system's own packages on the computer this tool runs on: at least 11.4.2, or of the 10.5, 10.6, 10.11, 11.0, 11.1 or 11.2 series at least 10.5.25, 10.6.18, 10.11.8, 11.0.6, 11.1.5 or 11.2.4.",
		"mariadb.transfer.fix_client_network":  "Install the MariaDB client programs (mariadb-dump and mariadb), at least 11.4.2, from the system's own packages on the computer this tool runs on. A client of an older series is taken only over the server's local socket, because over this connection it would hand a weak hash of the password to whatever answers.",
		"mariadb.transfer.fix_client_verified": "Install the MariaDB client programs (mariadb-dump and mariadb), at least 11.4.2, from the system's own packages on the computer this tool runs on. Under TLS verified the client programs are held to the very certificate this tool verified, by its fingerprint, which a client older than 11.4.2 cannot be given. A client of an older series is taken only over the server's local socket.",
		"mariadb.transfer.note":                "MariaDB runs the file statement by statement: when a statement fails, or the import is stopped, the import ends there and what the statements before it did is kept.",
		"mariadb.transfer.code":                "The file holds statements this check does not class as plain data or structure: code it defines (procedures, functions, triggers or events), or statements outside the shapes mariadb-dump writes. This tool does not judge what they do. Code runs now while the file loads or later; a routine or view of SQL SECURITY INVOKER runs with the rights of whoever calls or reads it. Nothing is claimed about the statements after the first such one but their count.",

		"mariadb.transfer.refuse.text":         "The file is not UTF-8 text, or holds a NUL byte.",
		"mariadb.transfer.refuse.unended":      "A string, a quoted name or a comment is not closed before the end of the statement.",
		"mariadb.transfer.refuse.command":      "A command of the mariadb client (a backslash outside quotes, or a client command at a statement's start): the client would run it itself instead of sending it to the server.",
		"mariadb.transfer.refuse.delimiter":    "A DELIMITER command that is not alone on its line between statements, or that sets a delimiter other than ; ;; // or $$.",
		"mariadb.transfer.refuse.comment_line": "A line that starts with -- or # inside a statement or a comment, which the client and the server could read differently.",
		"mariadb.transfer.refuse.control":      "A control character outside quotes.",
		"mariadb.transfer.refuse.executed":     "An executed comment (/*! ... */) that the server would skip or read differently: a version it does not run, one inside another, a comment or a statement's end inside it, or one left open.",
		"mariadb.transfer.refuse.reading":      "Text that the server could cut into words differently from this check.",
		"mariadb.transfer.refuse.long":         "A statement too long for this check to read whole.",
		"mariadb.transfer.refuse.files":        "Reads or writes files of the server or of this computer.",
		"mariadb.transfer.refuse.users":        "Makes, changes or removes accounts or roles, or sets a password.",
		"mariadb.transfer.refuse.rights":       "Gives or takes rights.",
		"mariadb.transfer.refuse.switch":       "Moves to another database or takes another role.",
		"mariadb.transfer.refuse.outside":      "Acts outside the database: on another database, the server's own databases, its settings, plugins, other servers, files of a table elsewhere, or a storage engine that reaches outside the server.",
		"mariadb.transfer.refuse.encoding":     "Changes how the server reads the rest of the file: a client character set other than UTF-8, an SQL mode that changes how quotes and backslashes are read, or a value put back that was not saved from the same setting.",
		"mariadb.transfer.refuse.setting":      "Sets a setting this check does not know.",
		"mariadb.transfer.refuse.definer":      "Makes a definition that would run as another account (DEFINER).",
		"mariadb.transfer.refuse.dynamic":      "Runs a statement made while the file runs, which this check cannot see.",
		"mariadb.transfer.refuse.restore":      "Follows a setting put back from a variable that the file could have changed before, so that how the server reads what follows cannot be told: only plain settings in plain ASCII text, without backslashes or double quotes, may follow it.",
		"mariadb.transfer.refuse.unknown":      "A statement this check does not know, or does not let run in an import; mariadb-dump does not write it.",
		"mariadb.transfer.refuse.line":         "A line longer than 16 MiB: the client could cut it otherwise than this check reads it.",
		"mariadb.transfer.refuse.pieces":       "A text the client sends to the server as one holds several statements, other than the body of one procedure, function, trigger or event or of one BEGIN NOT ATOMIC block: the server would run each.",
		"mariadb.transfer.refuse.timeout":      "Names the time limit of a statement (max_statement_time), which the import gives the session itself.",
		"mariadb.transfer.refuse.lock":         "Gives back named locks, by one of which the import finds its client's connection to stop it.",
	},
	"tr": {
		"mariadb.transfer.drop_first":          "Önce her tabloyu ve görünümü kaldır",
		"mariadb.transfer.drop_first.help":     "Dosya, bunları zaten tutan bir veritabanına aktarılmak üzere, her tabloyu ve görünümü varsa kaldırıp yeniden oluşturur.",
		"mariadb.transfer.routines":            "Saklı yordamlar ve işlevler",
		"mariadb.transfer.routines.help":       "Dosya, veritabanının saklı yordamlarını ve işlevlerini de oluşturur.",
		"mariadb.transfer.events":              "Zamanlanmış olaylar",
		"mariadb.transfer.events.help":         "Dosya, veritabanının zamanlanmış olaylarını da oluşturur. Bunlar, dosyanın aktarıldığı veritabanında kendi zamanlarında çalışır.",
		"mariadb.transfer.fix_client":          "Bu aracın çalıştığı bilgisayara, sistemin kendi paketlerinden MariaDB istemci programlarını (mariadb-dump ve mariadb) kurun: en az 11.4.2; ya da 10.5, 10.6, 10.11, 11.0, 11.1 veya 11.2 serisinden en az 10.5.25, 10.6.18, 10.11.8, 11.0.6, 11.1.5 veya 11.2.4.",
		"mariadb.transfer.fix_client_network":  "Bu aracın çalıştığı bilgisayara, sistemin kendi paketlerinden MariaDB istemci programlarını (mariadb-dump ve mariadb) en az 11.4.2 sürümüyle kurun. Daha eski bir serinin istemcisi yalnız sunucunun yerel soketi üzerinden kabul edilir; bu bağlantı üzerinden parolanın zayıf bir özetini karşısına çıkan her sunucuya verirdi.",
		"mariadb.transfer.fix_client_verified": "Bu aracın çalıştığı bilgisayara, sistemin kendi paketlerinden MariaDB istemci programlarını (mariadb-dump ve mariadb) en az 11.4.2 sürümüyle kurun. Doğrulanmış TLS altında istemci programları, bu aracın doğruladığı sertifikanın kendisine parmak iziyle bağlanır; 11.4.2'den eski bir istemciye parmak izi verilemez. Daha eski bir serinin istemcisi yalnız sunucunun yerel soketi üzerinden kabul edilir.",
		"mariadb.transfer.note":                "MariaDB dosyayı komut komut çalıştırır: bir komut başarısız olursa ya da aktarma durdurulursa aktarma orada biter ve ondan önceki komutların yaptıkları kalır.",
		"mariadb.transfer.code":                "Dosya, bu denetimin düz veri ya da yapı olarak sınıflamadığı komutlar içeriyor: tanımladığı kod (yordamlar, işlevler, tetikleyiciler ya da olaylar) ya da mariadb-dump'ın yazdığı biçimlerin dışındaki komutlar. Bu araç bunların ne yaptığını değerlendirmez. Kod şimdi dosya yüklenirken ya da daha sonra çalışır; SQL SECURITY INVOKER olan bir yordam ya da görünüm, onu çağıranın ya da okuyanın yetkileriyle çalışır. Bu türden ilk komuttan sonraki komutlar için sayıları dışında hiçbir şey söylenmez.",

		"mariadb.transfer.refuse.text":         "Dosya UTF-8 metin değil ya da bir NUL baytı içeriyor.",
		"mariadb.transfer.refuse.unended":      "Bir metin, tırnaklı bir ad ya da bir açıklama komutun sonundan önce kapanmıyor.",
		"mariadb.transfer.refuse.command":      "Bir mariadb istemci komutu (tırnak dışında ters eğik çizgi ya da bir komutun başında bir istemci komutu): istemci bunu sunucuya göndermek yerine kendisi çalıştırırdı.",
		"mariadb.transfer.refuse.delimiter":    "Komutlar arasında kendi satırında tek başına durmayan ya da ; ;; // veya $$ dışında bir ayırıcı belirleyen bir DELIMITER komutu.",
		"mariadb.transfer.refuse.comment_line": "Bir komutun ya da bir açıklamanın içinde -- veya # ile başlayan, istemci ile sunucunun farklı okuyabileceği bir satır.",
		"mariadb.transfer.refuse.control":      "Tırnak dışında bir denetim karakteri.",
		"mariadb.transfer.refuse.executed":     "Sunucunun atlayacağı ya da farklı okuyacağı bir çalıştırılan açıklama (/*! ... */): çalıştırmadığı bir sürüm, iç içe olanlar, içinde bir açıklama ya da bir komut sonu, ya da açık kalan bir tane.",
		"mariadb.transfer.refuse.reading":      "Sunucunun bu denetimden farklı biçimde sözcüklere ayırabileceği bir metin.",
		"mariadb.transfer.refuse.long":         "Bu denetimin bütünüyle okuyamayacağı kadar uzun bir komut.",
		"mariadb.transfer.refuse.files":        "Sunucunun ya da bu bilgisayarın dosyalarını okuyor ya da yazıyor.",
		"mariadb.transfer.refuse.users":        "Hesap ya da rol oluşturuyor, değiştiriyor, kaldırıyor veya bir parola belirliyor.",
		"mariadb.transfer.refuse.rights":       "Yetki veriyor ya da alıyor.",
		"mariadb.transfer.refuse.switch":       "Başka bir veritabanına geçiyor ya da başka bir rol alıyor.",
		"mariadb.transfer.refuse.outside":      "Veritabanının dışında iş yapıyor: başka bir veritabanında, sunucunun kendi veritabanlarında, ayarlarında, eklentilerinde, başka sunucularda, bir tablonun başka yerdeki dosyalarında ya da sunucunun dışına uzanan bir depolama motorunda.",
		"mariadb.transfer.refuse.encoding":     "Sunucunun dosyanın geri kalanını okuma biçimini değiştiriyor: UTF-8 dışında bir istemci karakter kümesi, tırnakların ve ters eğik çizgilerin okunuşunu değiştiren bir SQL kipi ya da aynı ayardan saklanmamış bir değerin geri konması.",
		"mariadb.transfer.refuse.setting":      "Bu denetimin tanımadığı bir ayarı değiştiriyor.",
		"mariadb.transfer.refuse.definer":      "Başka bir hesap olarak çalışacak bir tanım oluşturuyor (DEFINER).",
		"mariadb.transfer.refuse.dynamic":      "Dosya çalışırken oluşturulan ve bu denetimin göremediği bir komutu çalıştırıyor.",
		"mariadb.transfer.refuse.restore":      "Dosyanın daha önce değiştirmiş olabileceği bir değişkenden geri konan bir ayardan sonra geliyor; sunucunun ardından geleni nasıl okuyacağı bilinemez: ardından yalnızca ters eğik çizgi ve çift tırnak içermeyen düz ASCII metinde basit ayarlar gelebilir.",
		"mariadb.transfer.refuse.unknown":      "Bu denetimin tanımadığı ya da bir aktarmada çalışmasına izin vermediği bir komut; mariadb-dump bunu yazmaz.",
		"mariadb.transfer.refuse.line":         "16 MiB'tan uzun bir satır: istemci onu bu denetimin okuduğundan farklı yerden bölebilirdi.",
		"mariadb.transfer.refuse.pieces":       "İstemcinin sunucuya tek parça gönderdiği bir metin, tek bir yordamın, işlevin, tetikleyicinin, olayın ya da tek bir BEGIN NOT ATOMIC bloğunun gövdesi dışında birden çok komut içeriyor: sunucu her birini çalıştırırdı.",
		"mariadb.transfer.refuse.timeout":      "Aktarmanın oturuma kendisinin verdiği komut süre sınırını (max_statement_time) anıyor.",
		"mariadb.transfer.refuse.lock":         "Aktarmanın, istemcisinin bağlantısını durdurmak için bulduğu adlı kilitlerden birini bırakıyor.",
	},
}

// withTransferTexts adds the texts of export and import to the driver's
// others.
func withTransferTexts(texts engine.Texts) engine.Texts {
	for lang, entries := range transferTexts {
		if texts[lang] == nil {
			texts[lang] = map[engine.Text]string{}
		}
		for k, v := range entries {
			texts[lang][k] = v
		}
	}
	return texts
}
