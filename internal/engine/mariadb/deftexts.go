package mariadb

import "github.com/CelikBros/celikdbmanager/internal/engine"

// The texts of the event kind (OwnKinds).
const (
	kindEventTitle engine.Text = ID + ".kind.event"
	kindEventGroup engine.Text = ID + ".kind.events"
)

// definitionTexts are the texts of the event kind and the notes of a
// definition and of its changes (definitions.go), in every language.
//
// What follows a rename: a view, a routine and a trigger keep the text they
// were made from and find what they use by its name when they run ("CREATE
// VIEW": the view's definition is stored as text; "Stored Routines"), so
// nothing follows a view's new name. An event is named only by the statements
// that alter or drop it.
var definitionTexts = engine.Texts{
	"en": {
		kindEventTitle: "Event",
		kindEventGroup: "Events",

		noteDefCommits: "Each statement is committed as soon as it runs; nothing of it can be undone afterwards.",
		noteDefViewReplace: "A replace makes the view anew from the text: its definer becomes the account the text names, " +
			"or yours where it names none, and its SQL SECURITY and algorithm what the text says.",
		noteDefRoutine: "A replace makes the routine anew from the text: its definer becomes the account the text names, or " +
			"yours where it names none, and its SQL SECURITY, comment and other characteristics what the text says. The " +
			"rights others were given on it stay.",
		noteDefNotWhole: "The server replaces it as a drop followed by a make in one statement; if the make fails after the " +
			"drop, the old one is gone.",
		noteDefTrigger: "A replace makes the trigger anew from the text: its definer becomes the account the text names, or " +
			"yours where it names none.",
		noteDefEvent: "A replace makes the event anew from the text: its definer, its schedule and whether it is enabled " +
			"become what the text says.",
		noteDefSQLMode: "It was made under another SQL mode than this connection's; a replace stores this connection's mode " +
			"with it, which may change how its body runs.",
		noteDefTimeZone: "Its times are read in the time zone it was made in, which is not this connection's; a replace " +
			"stores this connection's time zone with it.",
		noteDefRunsAs: "The code runs with the rights of the account shown (its definer), not of the one who uses it.",
		noteDefRunsAsText: "The text names the account whose rights the code runs with in a form the tool does not read " +
			"exactly; the text decides it.",
		noteDefDefinerChange: "After the replace the code runs with the rights of another account than now.",
		noteDefInPlace:       "Whatever uses the object uses the new text at once.",
		noteDefUse:           "Names without a database in the text are those of this database, for this change only.",
		noteDefRenameView: "Views, routines and triggers that use the view name it in their text, and no longer find it " +
			"under the old name.",
		noteDefRenameEvent: "Statements and programs that name the event by its old name no longer find it.",
		noteDefDrop: "The server does not check what uses the object: a view, routine or trigger that uses it fails when " +
			"it next runs.",
		noteDefSchedulerOff: "The server's event scheduler is off: no event runs until it is switched on.",
		noteDefEventRuns: "The event is made switched on, and the server's event scheduler runs: it runs the event at the " +
			"first time of its schedule, which may be at once (AT a time that has come, or EVERY without STARTS, which starts " +
			"when the event is made), with the rights of its definer. DISABLE makes it switched off.",
	},
	"tr": {
		kindEventTitle: "Olay",
		kindEventGroup: "Olaylar",

		noteDefCommits: "Her deyim çalışır çalışmaz kaydedilir; sonradan hiçbir şeyi geri alınamaz.",
		noteDefViewReplace: "Değiştirme görünümü metinden yeniden yapar: tanımlayıcısı metnin adını verdiği hesap, ad " +
			"verilmemişse sizin hesabınız olur; SQL SECURITY ve algoritması metnin söylediği olur.",
		noteDefRoutine: "Değiştirme yordamı metinden yeniden yapar: tanımlayıcısı metnin adını verdiği hesap, ad verilmemişse " +
			"sizin hesabınız olur; SQL SECURITY, açıklaması ve diğer özellikleri metnin söylediği olur. Başkalarına " +
			"üzerinde verilmiş haklar kalır.",
		noteDefNotWhole: "Sunucu bunu tek deyimde önce kaldırıp sonra yaparak değiştirir; kaldırmadan sonra yapma başarısız " +
			"olursa eskisi gitmiş olur.",
		noteDefTrigger: "Değiştirme tetikleyiciyi metinden yeniden yapar: tanımlayıcısı metnin adını verdiği hesap, ad " +
			"verilmemişse sizin hesabınız olur.",
		noteDefEvent: "Değiştirme olayı metinden yeniden yapar: tanımlayıcısı, zamanlaması ve açık olup olmadığı metnin " +
			"söylediği olur.",
		noteDefSQLMode: "Bu, bu bağlantınınkinden başka bir SQL kipiyle yapılmış; değiştirme onunla bu bağlantının kipini " +
			"saklar, bu da gövdesinin nasıl çalıştığını değiştirebilir.",
		noteDefTimeZone: "Zamanları, yapıldığı saat diliminde okunur ve bu, bu bağlantınınki değil; değiştirme onunla bu " +
			"bağlantının saat dilimini saklar.",
		noteDefRunsAs: "Kod, onu kullananın değil gösterilen hesabın (tanımlayıcısının) haklarıyla çalışır.",
		noteDefRunsAsText: "Metin, kodun hangi hesabın haklarıyla çalışacağını aracın tam okuyamadığı bir biçimde " +
			"söylüyor; buna metin karar verir.",
		noteDefDefinerChange: "Değiştirmeden sonra kod, şimdikinden başka bir hesabın haklarıyla çalışır.",
		noteDefInPlace:       "Nesneyi kullanan her şey yeni metni hemen kullanır.",
		noteDefUse:           "Metinde veritabanı yazılmamış adlar, yalnızca bu değişiklik için, bu veritabanınınkilerdir.",
		noteDefRenameView: "Görünümü kullanan görünümler, yordamlar ve tetikleyiciler onun adını metinlerinde yazar; eski " +
			"adla artık bulamazlar.",
		noteDefRenameEvent: "Olayı eski adıyla anan deyimler ve programlar onu artık bulamaz.",
		noteDefDrop: "Sunucu nesneyi neyin kullandığını denetlemez: onu kullanan bir görünüm, yordam ya da tetikleyici bir " +
			"sonraki çalışmasında hata verir.",
		noteDefSchedulerOff: "Sunucunun olay zamanlayıcısı kapalı: açılana kadar hiçbir olay çalışmaz.",
		noteDefEventRuns: "Olay açık olarak yapılır ve sunucunun olay zamanlayıcısı çalışıyor: olayı zamanlamasının ilk " +
			"anında çalıştırır; bu an hemen olabilir (gelmiş bir AT zamanı ya da STARTS olmadan EVERY, olay yapıldığı anda " +
			"başlar). Olay tanımlayanın haklarıyla çalışır. DISABLE onu kapalı yapar.",
	},
}

func withDefinitionTexts(texts engine.Texts) engine.Texts {
	for lang, entries := range definitionTexts {
		if texts[lang] == nil {
			texts[lang] = map[engine.Text]string{}
		}
		for k, v := range entries {
			texts[lang][k] = v
		}
	}
	return texts
}
