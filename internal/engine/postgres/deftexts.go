package postgres

import "github.com/CelikBros/celikdbmanager/internal/engine"

// definitionTexts are the notes of a definition and of its changes
// (definitions.go), in every language.
//
// What follows a rename, from "Dependency Tracking" of the documentation of
// PostgreSQL 17: a view, a rule and a trigger refer to the objects they use
// by their identity, recorded in pg_depend, so they follow a new name. For a
// function "PostgreSQL ... does not track dependencies that can only be known
// by examining the function body", except a body in the SQL standard's style
// (BEGIN ATOMIC), which "is parsed at function definition time and all
// dependencies recognized by the parser are stored": a body written as a
// string finds what it uses by name when it runs.
var definitionTexts = engine.Texts{
	"en": {
		noteViewKept: "A replace keeps the view's owner, its rights and its comment. Its options and its check option become " +
			"what the text says, and none where it says none. The new query must give the same columns, with the same names, " +
			"in the same order and of the same types; it may add columns at the end.",
		noteViewRights: "The tables the view reads are read with the rights of the view's owner, not of the one who reads " +
			"the view, unless the view's option security_invoker is on (from version 15).",
		noteMatviewRuns: "The view's query runs now, as the view is made with its data (WITH DATA, the default): the functions " +
			"it calls run with your rights, and the time it takes counts within this change's time limit. A replace makes the " +
			"view anew and runs the query again. WITH NO DATA makes it empty, to be filled later by REFRESH MATERIALIZED VIEW.",
		noteMatviewDrop: "The server cannot replace a materialized view in place: it is dropped and made again from the text. " +
			"Its indexes, its comment and its rights are not kept, and you become its owner. If another object uses it, the " +
			"server refuses the drop and nothing is changed.",
		noteRoutineKept: "A replace keeps the owner, the rights and the comment. Every other property (SECURITY DEFINER, " +
			"settings, volatility, cost and the like) becomes what the text says.",
		noteRoutineSignature: "The name and the types of the arguments cannot change in place: a text with other arguments " +
			"would make a second function, and is undone. The server refuses another type of result.",
		noteTriggerKept: "A replace keeps the trigger and its comment; when it fires and what it runs become what the text says.",
		noteTriggerDrop: "This trigger cannot be replaced in place: it is dropped and made again from the text, and its " +
			"comment is not kept.",
		noteTriggerDisabled: "The trigger is switched off now; a replace switches it on.",
		noteRunsAsOwner:     "The code runs with the rights of its owner (shown), not of the one who calls it (SECURITY DEFINER).",
		noteInPlace:         "Whatever uses the object uses the new text as soon as the change is committed.",
		noteSearchPath: "Names without a schema in the text are those of this schema (after the server's own catalogue), " +
			"for this change only.",
		noteRename: "Views, rules and triggers refer to the object itself and follow the new name. Function bodies written " +
			"as text, and programs, refer to it by name and no longer find it under the old one.",
		noteRenameRoutine: "Views, triggers and bodies written with BEGIN ATOMIC refer to the function itself and follow " +
			"the new name. Bodies written as text, and programs, call it by name and no longer find it under the old one.",
		noteDrop: "If another object uses this one, the server refuses the drop and nothing is changed; nothing is dropped with it.",
	},
	"tr": {
		noteViewKept: "Değiştirme, görünümün sahibini, haklarını ve açıklamasını korur. Seçenekleri ve denetim seçeneği metnin " +
			"söylediği olur; metin bir şey söylemiyorsa hiçbiri kalmaz. Yeni sorgu aynı sütunları aynı adlarla, aynı sırada ve " +
			"aynı türlerde vermelidir; sona sütun ekleyebilir.",
		noteViewRights: "Görünümün okuduğu tablolar, görünümü okuyanın değil görünümün sahibinin haklarıyla okunur; görünümün " +
			"security_invoker seçeneği açıksa (sürüm 15'ten başlayarak) öyle olmaz.",
		noteMatviewRuns: "Görünüm verisiyle (varsayılan WITH DATA) yapıldığı için sorgusu şimdi çalışır: çağırdığı işlevler " +
			"sizin haklarınızla çalışır ve geçen süre bu değişikliğin süre sınırına dahildir. Değiştirme görünümü yeniden yapar ve " +
			"sorguyu yeniden çalıştırır. WITH NO DATA onu boş yapar; sonra REFRESH MATERIALIZED VIEW ile doldurulur.",
		noteMatviewDrop: "Sunucu gerçekleştirilmiş bir görünümü yerinde değiştiremez: görünüm kaldırılır ve metinden yeniden " +
			"yapılır. Dizinleri, açıklaması ve hakları korunmaz; sahibi siz olursunuz. Onu başka bir nesne kullanıyorsa sunucu " +
			"kaldırmayı reddeder ve hiçbir şey değişmez.",
		noteRoutineKept: "Değiştirme sahibi, hakları ve açıklamayı korur. Diğer her özellik (SECURITY DEFINER, ayarlar, " +
			"oynaklık, maliyet gibi) metnin söylediği olur.",
		noteRoutineSignature: "Ad ve argüman türleri yerinde değişemez: başka argümanlı bir metin ikinci bir işlev yapar ve " +
			"geri alınır. Sunucu başka bir sonuç türünü reddeder.",
		noteTriggerKept:     "Değiştirme tetikleyiciyi ve açıklamasını korur; ne zaman çalıştığı ve neyi çalıştırdığı metnin söylediği olur.",
		noteTriggerDrop:     "Bu tetikleyici yerinde değiştirilemez: kaldırılır ve metinden yeniden yapılır; açıklaması korunmaz.",
		noteTriggerDisabled: "Tetikleyici şu an kapalı; değiştirme onu açar.",
		noteRunsAsOwner:     "Kod, onu çağıranın değil sahibinin (gösterilen) haklarıyla çalışır (SECURITY DEFINER).",
		noteInPlace:         "Nesneyi kullanan her şey, değişiklik kaydedilir kaydedilmez yeni metni kullanır.",
		noteSearchPath: "Metinde şeması yazılmamış adlar, yalnızca bu değişiklik için, bu şemanınkilerdir (sunucunun kendi " +
			"kataloğundan sonra).",
		noteRename: "Görünümler, kurallar ve tetikleyiciler nesnenin kendisine bağlıdır ve yeni adı izler. Metin olarak " +
			"yazılmış işlev gövdeleri ve programlar ona adıyla başvurur; eski adla artık bulamazlar.",
		noteRenameRoutine: "Görünümler, tetikleyiciler ve BEGIN ATOMIC ile yazılmış gövdeler işlevin kendisine bağlıdır ve " +
			"yeni adı izler. Metin olarak yazılmış gövdeler ve programlar onu adıyla çağırır; eski adla artık bulamazlar.",
		noteDrop: "Bu nesneyi başka bir nesne kullanıyorsa sunucu kaldırmayı reddeder ve hiçbir şey değişmez; onunla birlikte " +
			"hiçbir şey kaldırılmaz.",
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
