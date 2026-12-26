package plugin

import (
	"fmt"
	"strings"
)

// A request may have an input the plugin's tool doesn't list. What can be
// said in words goes at the end of its prompt, as Batiyao's own ChatGPT
// tools do; what changes nothing the person would miss is left out; for the
// rest the request is refused (the plugin page, "What it doesn't take").

// leftOut says whether an input a tool doesn't list is dropped: a seed no
// tool has to keep to, a length that is only a most, the language of a
// recording (a hint), and an edit whose prompt says the look.
func leftOut(kind, name string, v any) bool {
	switch name {
	case "seed", "max_tokens":
		return true
	case "language":
		return kind == "audio.transcribe"
	case "operation":
		return kind == "image.edit" && v == "restyle"
	}
	return false
}

// inWords is an input a tool doesn't list, for the end of its prompt, or "".
func inWords(kind, name string, v any) string {
	s, _ := v.(string)
	s = strings.TrimRight(line(s), ".")
	if s != "" {
		switch name {
		case "language":
			if strings.HasPrefix(kind, "music.") {
				return "Sing in " + languageName(s) + "."
			}
			return "Answer in " + languageName(s) + "."
		case "style":
			return "Style: " + s + "."
		case "negative_prompt":
			return "Leave out: " + s + "."
		case "key":
			return "Key: " + s + "."
		case "time_signature":
			if s == "6" {
				return "Time signature: 6/8."
			}
			return "Time signature: " + s + "/4."
		}
		return ""
	}
	switch {
	case name == "instrumental" && v == true:
		return "Instrumental, with no singing."
	case name == "bpm":
		return fmt.Sprintf("Tempo: %v beats per minute.", v)
	}
	return ""
}

// languageName is a language tag's name in English.
func languageName(tag string) string {
	switch strings.ToLower(tag) {
	case "zh-hant", "zh-tw", "zh-hk":
		return "Traditional Chinese"
	case "zh-hans", "zh-cn":
		return "Simplified Chinese"
	case "pt-br":
		return "Brazilian Portuguese"
	}
	code, more, _ := strings.Cut(strings.ToLower(tag), "-")
	for _, l := range strings.Split(languageNames, ",") {
		if c, name, _ := strings.Cut(l, ":"); c == code {
			if more != "" {
				return name + " (" + tag + ")"
			}
			return name
		}
	}
	return "the language with the code " + clip(tag, 35)
}

// ISO 639-1.
const languageNames = "aa:Afar,ab:Abkhazian,af:Afrikaans,ak:Akan,am:Amharic,an:Aragonese,ar:Arabic,as:Assamese,av:Avaric,ay:Aymara,az:Azerbaijani,ba:Bashkir,be:Belarusian,bg:Bulgarian," +
	"bi:Bislama,bm:Bambara,bn:Bengali,bo:Tibetan,br:Breton,bs:Bosnian,ca:Catalan,ce:Chechen,ch:Chamorro,co:Corsican,cr:Cree,cs:Czech,cu:Church Slavic,cv:Chuvash,cy:Welsh,da:Danish,de:German," +
	"dv:Divehi,dz:Dzongkha,ee:Ewe,el:Greek,en:English,eo:Esperanto,es:Spanish,et:Estonian,eu:Basque,fa:Persian,ff:Fulah,fi:Finnish,fj:Fijian,fo:Faroese,fr:French,fy:Western Frisian,ga:Irish," +
	"gd:Scottish Gaelic,gl:Galician,gn:Guarani,gu:Gujarati,gv:Manx,ha:Hausa,he:Hebrew,hi:Hindi,ho:Hiri Motu,hr:Croatian,ht:Haitian Creole,hu:Hungarian,hy:Armenian,hz:Herero,ia:Interlingua,id:Indonesian," +
	"ie:Interlingue,ig:Igbo,ii:Sichuan Yi,ik:Inupiaq,io:Ido,is:Icelandic,it:Italian,iu:Inuktitut,ja:Japanese,jv:Javanese,ka:Georgian,kg:Kongo,ki:Kikuyu,kj:Kuanyama,kk:Kazakh,kl:Kalaallisut,km:Khmer," +
	"kn:Kannada,ko:Korean,kr:Kanuri,ks:Kashmiri,ku:Kurdish,kv:Komi,kw:Cornish,ky:Kyrgyz,la:Latin,lb:Luxembourgish,lg:Ganda,li:Limburgish,ln:Lingala,lo:Lao,lt:Lithuanian,lu:Luba-Katanga,lv:Latvian," +
	"mg:Malagasy,mh:Marshallese,mi:Maori,mk:Macedonian,ml:Malayalam,mn:Mongolian,mr:Marathi,ms:Malay,mt:Maltese,my:Burmese,na:Nauru,nb:Norwegian Bokmål,nd:North Ndebele,ne:Nepali,ng:Ndonga,nl:Dutch," +
	"nn:Norwegian Nynorsk,no:Norwegian,nr:South Ndebele,nv:Navajo,ny:Chichewa,oc:Occitan,oj:Ojibwa,om:Oromo,or:Odia,os:Ossetic,pa:Punjabi,pi:Pali,pl:Polish,ps:Pashto,pt:Portuguese,qu:Quechua," +
	"rm:Romansh,rn:Rundi,ro:Romanian,ru:Russian,rw:Kinyarwanda,sa:Sanskrit,sc:Sardinian,sd:Sindhi,se:Northern Sami,sg:Sango,si:Sinhala,sk:Slovak,sl:Slovenian,sm:Samoan,sn:Shona,so:Somali," +
	"sq:Albanian,sr:Serbian,ss:Swati,st:Southern Sotho,su:Sundanese,sv:Swedish,sw:Swahili,ta:Tamil,te:Telugu,tg:Tajik,th:Thai,ti:Tigrinya,tk:Turkmen,tl:Tagalog,tn:Tswana,to:Tongan,tr:Turkish," +
	"ts:Tsonga,tt:Tatar,tw:Twi,ty:Tahitian,ug:Uyghur,uk:Ukrainian,ur:Urdu,uz:Uzbek,ve:Venda,vi:Vietnamese,vo:Volapük,wa:Walloon,wo:Wolof,xh:Xhosa,yi:Yiddish,yo:Yoruba,za:Zhuang,zh:Chinese,zu:Zulu"
