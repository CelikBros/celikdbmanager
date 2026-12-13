package postgres

import "github.com/CelikBros/celikdbmanager/internal/engine"

// transferTexts are the texts of export and import, in every language.
var transferTexts = engine.Texts{
	"en": {
		"postgresql.transfer.drop_first":      "Drop each object first",
		"postgresql.transfer.drop_first.help": "The file drops each object, where it exists, before it makes it again, for an import into a database that holds them.",
		"postgresql.transfer.fix_client":      "Install the PostgreSQL client programs (pg_dump and psql) from the system's own packages, of the server's major version or newer, on the computer this tool runs on: at least 17.6, or, for a server of 16 or older, of the 16 series at least 16.10.",
		"postgresql.transfer.note":            "The tool opens one transaction for the file and commits it only after the whole file was fed to psql: when a statement fails, the import is stopped or the tool ends, nothing of the file is kept. This holds for a file the check reads as plain; in a file with code or unclassed statements, a statement the check cannot see could end the transaction earlier.",
		"postgresql.transfer.code":            "The file holds statements this check does not class as plain data or structure: code it defines (functions, procedures, triggers, rules, aggregates, operators, casts, types or extensions), or statements outside the shapes pg_dump writes. This tool does not judge what they do. Code runs now while the file loads or later; a function that is not SECURITY DEFINER runs with the rights of whoever calls it or uses the table, view or default it belongs to. Nothing is claimed about the statements after the first such one but their count.",

		"postgresql.transfer.refuse.text":                "The file is not UTF-8 text, or holds a NUL byte.",
		"postgresql.transfer.refuse.copy_end":            "A line of COPY rows that psql and the server could end the rows at differently: a carriage return, a \\. that is not alone on its line or that ends the file without a line feed, or a backslash at the line's end; or rows that run to the end of the file without \\. on a line of its own.",
		"postgresql.transfer.refuse.unicode":             "A string or a name written with Unicode escapes (U&), which pg_dump does not write.",
		"postgresql.transfer.refuse.continued":           "An E'' string is continued on the next line, which psql and the server read differently; pg_dump does not write this.",
		"postgresql.transfer.refuse.vertical_tab":        "A vertical tab stands between the statement's words, which PostgreSQL 16 and older read differently from 17 and newer; pg_dump does not write this.",
		"postgresql.transfer.refuse.vertical_tab_escape": "An E'' string holds the escape \\v, which PostgreSQL 17 and newer read as a vertical tab and 16 and older as the letter v; pg_dump does not write this.",
		"postgresql.transfer.refuse.owner":               "Hands an object to another role (OWNER TO, AUTHORIZATION).",
		"postgresql.transfer.refuse.definer":             "Makes a function that runs with the importing user's rights whoever calls it (SECURITY DEFINER): every role could act with those rights through it.",
		"postgresql.transfer.refuse.unended":             "A statement, a string, a quoted name, a comment, parentheses or a block are not ended before the end of the file.",
		"postgresql.transfer.refuse.empty_after_copy":    "An empty statement (a semicolon alone) follows the rows of a COPY: psql stops reading the file there.",
		"postgresql.transfer.refuse.line":                "A line longer than 64 MiB: psql could read it otherwise than this check.",
		"postgresql.transfer.refuse.pieces":              "A text psql sends to the server as one holds several statements, other than the parts of a BEGIN ATOMIC body or of a rule's action: the server would run each.",
		"postgresql.transfer.refuse.timeout":             "Names a time limit (statement_timeout, lock_timeout, transaction_timeout and the like) that the import gives the session itself.",
		"postgresql.transfer.refuse.settings":            "Reads or writes the pg_settings view, through which a setting that changes how the file is read could change.",
		"postgresql.transfer.refuse.variable":            "A psql variable (a colon before a name): psql would put its value into the statement before it runs.",
		"postgresql.transfer.refuse.meta":                "A psql command (a backslash outside quotes): psql would run it itself instead of sending it to the server.",
		"postgresql.transfer.refuse.after_copy":          "Text follows COPY ... FROM stdin on its line: psql would run it after the rows.",
		"postgresql.transfer.refuse.function":            "Calls a function that reaches the server's files, programs, other servers or other sessions, that changes the session's settings, or that runs a text as SQL.",
		"postgresql.transfer.refuse.language":            "Makes a function in C or in an untrusted language, which runs outside the server's guard.",
		"postgresql.transfer.refuse.users":               "Makes, changes or removes roles.",
		"postgresql.transfer.refuse.rights":              "Gives or takes rights, or hands objects to other roles.",
		"postgresql.transfer.refuse.switch":              "Would run the rest of the file as another role.",
		"postgresql.transfer.refuse.outside":             "Acts outside the database: on another database, a tablespace, the server's settings, other servers, languages or event triggers.",
		"postgresql.transfer.refuse.transaction":         "Opens, ends or splits a transaction: the import opens the one transaction the file runs in itself.",
		"postgresql.transfer.refuse.encoding":            "Changes or names a setting that changes how psql and the server read the rest of the file: a client encoding other than UTF8, or standard_conforming_strings other than in the one SET pg_dump writes.",
		"postgresql.transfer.refuse.setting":             "Sets a setting this check does not know.",
		"postgresql.transfer.refuse.copy":                "A COPY other than FROM stdin reads or writes the server's files or runs a program.",
		"postgresql.transfer.refuse.unknown":             "A statement this check does not know, or does not let run in an import; pg_dump does not write it.",
	},
	"tr": {
		"postgresql.transfer.drop_first":      "Önce her nesneyi kaldır",
		"postgresql.transfer.drop_first.help": "Dosya, nesneleri zaten tutan bir veritabanına aktarılmak üzere, her nesneyi varsa kaldırıp yeniden oluşturur.",
		"postgresql.transfer.fix_client":      "Bu aracın çalıştığı bilgisayara, sistemin kendi paketlerinden, sunucunun ana sürümünde ya da daha yeni PostgreSQL istemci programlarını (pg_dump ve psql) kurun: en az 17.6; ya da 16 ve daha eski bir sunucu için 16 serisinden en az 16.10.",
		"postgresql.transfer.note":            "Araç dosya için tek bir işlem açar ve onu ancak dosyanın tamamı psql'e verildikten sonra onaylar: bir komut başarısız olursa, aktarma durdurulursa ya da araç kapanırsa dosyadan hiçbir şey kalmaz. Bu, denetimin düz okuduğu bir dosya için geçerlidir; kod ya da sınıflanmamış komut içeren bir dosyada, denetimin göremediği bir komut işlemi daha önce bitirebilir.",
		"postgresql.transfer.code":            "Dosya, bu denetimin düz veri ya da yapı olarak sınıflamadığı komutlar içeriyor: tanımladığı kod (işlevler, yordamlar, tetikleyiciler, kurallar, toplama işlevleri, işleçler, dönüşümler, türler ya da eklentiler) ya da pg_dump'ın yazdığı biçimlerin dışındaki komutlar. Bu araç bunların ne yaptığını değerlendirmez. Kod şimdi dosya yüklenirken ya da daha sonra çalışır; SECURITY DEFINER olmayan bir işlev, onu çağıranın ya da ait olduğu tabloyu, görünümü veya varsayılan değeri kullananın yetkileriyle çalışır. Bu türden ilk komuttan sonraki komutlar için sayıları dışında hiçbir şey söylenmez.",

		"postgresql.transfer.refuse.text":                "Dosya UTF-8 metin değil ya da bir NUL baytı içeriyor.",
		"postgresql.transfer.refuse.copy_end":            "COPY satırlarından biri, psql ile sunucunun satırları farklı yerlerde bitirebileceği bir satır: bir satır başı karakteri, satırında tek başına olmayan ya da dosyayı satır sonu olmadan bitiren bir \\. ya da satır sonunda bir ters eğik çizgi; ya da kendi satırında bir \\. olmadan dosyanın sonuna kadar süren satırlar.",
		"postgresql.transfer.refuse.unicode":             "Unicode kaçışlarıyla (U&) yazılmış bir metin ya da ad; pg_dump bunu yazmaz.",
		"postgresql.transfer.refuse.continued":           "Bir E'' metni sonraki satırda sürüyor; psql ile sunucu bunu farklı okur. pg_dump bunu yazmaz.",
		"postgresql.transfer.refuse.vertical_tab":        "Komutun sözcükleri arasında dikey sekme var; PostgreSQL 16 ve öncesi bunu 17 ve sonrasından farklı okur. pg_dump bunu yazmaz.",
		"postgresql.transfer.refuse.vertical_tab_escape": "Bir E'' metni \\v kaçışını içeriyor; PostgreSQL 17 ve sonrası bunu dikey sekme, 16 ve öncesi v harfi olarak okur. pg_dump bunu yazmaz.",
		"postgresql.transfer.refuse.owner":               "Bir nesneyi başka bir role devrediyor (OWNER TO, AUTHORIZATION).",
		"postgresql.transfer.refuse.definer":             "Kim çağırırsa çağırsın aktaran kullanıcının yetkileriyle çalışan bir işlev oluşturuyor (SECURITY DEFINER): her rol bu yetkilerle onun üzerinden iş yapabilirdi.",
		"postgresql.transfer.refuse.unended":             "Bir komut, bir metin, tırnaklı bir ad, bir açıklama, bir parantez ya da bir blok dosyanın sonundan önce bitmiyor.",
		"postgresql.transfer.refuse.empty_after_copy":    "Bir COPY'nin satırlarından hemen sonra boş bir komut (tek başına noktalı virgül) geliyor: psql dosyayı orada okumayı bırakır.",
		"postgresql.transfer.refuse.line":                "64 MiB'tan uzun bir satır: psql onu bu denetimden farklı okuyabilirdi.",
		"postgresql.transfer.refuse.pieces":              "psql'in sunucuya tek parça gönderdiği bir metin, bir BEGIN ATOMIC gövdesinin ya da bir kural eyleminin parçaları dışında birden çok komut içeriyor: sunucu her birini çalıştırırdı.",
		"postgresql.transfer.refuse.timeout":             "Aktarmanın oturuma kendisinin verdiği bir süre sınırını (statement_timeout, lock_timeout, transaction_timeout ve benzerleri) anıyor.",
		"postgresql.transfer.refuse.settings":            "Dosyanın okunma biçimini değiştiren bir ayarın değişebileceği pg_settings görünümünü okuyor ya da yazıyor.",
		"postgresql.transfer.refuse.variable":            "Bir psql değişkeni (bir addan önce iki nokta): psql, komut çalışmadan önce onun değerini komuta koyardı.",
		"postgresql.transfer.refuse.meta":                "Bir psql komutu (tırnak dışında ters eğik çizgi): psql bunu sunucuya göndermek yerine kendisi çalıştırırdı.",
		"postgresql.transfer.refuse.after_copy":          "COPY ... FROM stdin satırında komuttan sonra metin var: psql bunu satırlardan sonra çalıştırırdı.",
		"postgresql.transfer.refuse.function":            "Sunucunun dosyalarına, programlarına, başka sunuculara ya da başka oturumlara uzanan, oturumun ayarlarını değiştiren ya da bir metni SQL olarak çalıştıran bir işlevi çağırıyor.",
		"postgresql.transfer.refuse.language":            "Sunucunun korumasının dışında çalışan, C ile ya da güvenilmeyen bir dille yazılmış bir işlev oluşturuyor.",
		"postgresql.transfer.refuse.users":               "Rol oluşturuyor, değiştiriyor ya da kaldırıyor.",
		"postgresql.transfer.refuse.rights":              "Yetki veriyor ya da alıyor veya nesneleri başka rollere devrediyor.",
		"postgresql.transfer.refuse.switch":              "Dosyanın geri kalanını başka bir rol olarak çalıştırırdı.",
		"postgresql.transfer.refuse.outside":             "Veritabanının dışında iş yapıyor: başka bir veritabanında, bir tablo alanında, sunucunun ayarlarında, başka sunucularda, dillerde ya da olay tetikleyicilerinde.",
		"postgresql.transfer.refuse.transaction":         "Bir işlem açıyor, bitiriyor ya da bölüyor: dosyanın içinde çalıştığı tek işlemi aktarma kendisi açar.",
		"postgresql.transfer.refuse.encoding":            "psql'in ve sunucunun dosyanın geri kalanını okuma biçimini değiştiren bir ayarı değiştiriyor ya da anıyor: UTF8 dışında bir istemci kodlaması ya da pg_dump'ın yazdığı tek SET dışında standard_conforming_strings.",
		"postgresql.transfer.refuse.setting":             "Bu denetimin tanımadığı bir ayarı değiştiriyor.",
		"postgresql.transfer.refuse.copy":                "FROM stdin dışındaki bir COPY, sunucunun dosyalarını okur ya da yazar veya bir program çalıştırır.",
		"postgresql.transfer.refuse.unknown":             "Bu denetimin tanımadığı ya da bir aktarmada çalışmasına izin vermediği bir komut; pg_dump bunu yazmaz.",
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
