[English](./README.md) · [Русский](./README.ru.md) · [Español](./README.es.md) · [中文](./README.zh-CN.md) · [فارسی](./README.fa.md) · [العربية](./README.ar.md)

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./site/media/logo-dark.png">
    <img alt="Noctis" src="./site/media/logo-light.png" width="120">
  </picture>
</p>

<p align="center"><strong>عميل وكيل لـ sing-box وxray-core وmihomo</strong></p>
<p align="center"><em>خوادمك الخاصة VLESS وTrojan وShadowsocks وWireGuard — من المتصفّح.</em></p>

<p align="center">
  <a href="https://chromewebstore.google.com/detail/noctis/nmhobajopepdpihahepaddpdifdcenpn"><img src="https://img.shields.io/chrome-web-store/v/nmhobajopepdpihahepaddpdifdcenpn?label=Chrome%20Web%20Store&color=4285F4" alt="Chrome Web Store"></a>
  <a href="./site/LICENSE.md"><img src="https://img.shields.io/badge/license-EULA-blue" alt="الترخيص: EULA"></a>
  <a href="https://github.com/c0nn3ct-info/noctis"><img src="https://img.shields.io/badge/helper-MIT-green" alt="المكوّن المحلي: MIT"></a>
  <a href="https://noctis.c0nn3ct.info"><img src="https://img.shields.io/badge/site-noctis.c0nn3ct.info-7c3aed" alt="الموقع"></a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./site/media/demo-ar-dark.gif">
    <img alt="Noctis demo" src="./site/media/demo-ar-light.gif" width="720">
  </picture>
</p>

> [!IMPORTANT]
> يوجّه Noctis المتصفّح المثبَّت فيه، لا الجهاز كله — أمّا بقية نظام التشغيل فتبقى على اتصالها. الإضافة مجانية بترخيص EULA مملوك؛ والمكوّن المحلي مفتوح المصدر (MIT).

Noctis عميل وكيل مجاني لـ VLESS وVMess وTrojan وShadowsocks وHysteria2 وTUIC وWireGuard وغيرها. يحفظ خوادمك واشتراكاتك وقواعد توجيهك، ويشغّل المحرّك الذي يحتاجه كل خادم. يصدر اليوم كإضافة لـ Chrome مع مكوّن محلي: الإضافة هي لوحة التحكّم، والمكوّن يشرف على المحرّك.

## ✨ المزايا

- **ثلاثة محرّكات، واحد لكل خادم** — تأتي sing-box وxray-core وmihomo معًا ويختار Noctis ما يحتاجه كل خادم: يشغّل sing-box كل بروتوكول يقرؤه، وxray-core وحده يبني xhttp، وmihomo يكرّر مجموعة sing-box دون ShadowTLS.
- **خوادم من روابط المشاركة أو رمز QR أو روابط الاشتراك** — الصق `vless://` أو `vmess://` أو `trojan://` أو `ss://` أو `hysteria2://` أو `tuic://` أو `wireguard://` — أو امسح رمز QR. تتحدّث روابط الاشتراك تلقائيًا وفق جدول زمني.
- **توجيه لكل قاعدة** — طابِق حسب النطاق أو GeoSite أو GeoIP. توجّه كل قاعدة إلى الوكيل أو مباشر أو حظر.
- **ثلاثة أوضاع توجيه** — الوضع الشامل يرسل كل شيء عبر الوكيل. وضع القواعد يوجّه المطابقات فقط. الوضع المباشر يتجاوز الوكيل بالكامل.
- **فحوصات السلامة + تجاوز الفشل التلقائي** — فحوصات زمن استجابة في الخلفية؛ نبض يدوي بنقرة واحدة لكل خادم. الخوادم المتعطّلة تخرج من المسار النشط.
- **قائمة مختصرة بالخوادم المثبّتة** — أبقِ ثلاثة مفضّلين أعلى النافذة المنبثقة. بدّل الخادم النشط دون فتح اللوحة الكاملة.
- **بثّ مباشر للسجلّات** — يُبثّ مخرَجا stdout وstderr من محرّك الوكيل إلى الإضافة. شخّص مشاكل الاتصال دون مغادرة المتصفّح.
- **النسخ الاحتياطي والنقل** — صدّر الخوادم والاشتراكات وملفات التعريف والإعدادات إلى ملف JSON واحد، ثم استورد الملف نفسه من جديد. ولكل ملف تعريف توجيه ملفه الخاص أيضًا، فتنتقل مجموعة القواعد بين المتصفحات والأجهزة دون إعادة كتابتها.
- **حماية من تسريب WebRTC** — مفتاح اختياري يحظر UDP خارج الوكيل كي لا يكشف WebRTC عنوان IP الحقيقي الخاص بك.
- **حظر الإعلانات والمتعقّبات بقاعدة واحدة** — عائلة `category-ads-all` موجودة ضمن اقتراحات حقل Geosite. أضِفها إلى مجموعة Block ليُسقط الملف الإعلانات والمتعقّبات.

## 🔌 بروتوكولات الوكيل المدعومة

`VLESS` · `VLESS Reality` · `VMess` · `Trojan` · `Shadowsocks` · `Hysteria/2` · `TUIC` · `WireGuard` · `AnyTLS` · `ShadowTLS` · `ShadowsocksR` · `AmneziaWG` · `Snell` · `Mieru` · `NaïveProxy` · `OpenVPN` · `SSH`

يدعم Noctis: VLESS (بما في ذلك VLESS Reality) وVMess وTrojan وShadowsocks وShadowsocksR وHysteria2 وTUIC وWireGuard وAmneziaWG وAnyTLS وShadowTLS وSnell وMieru وNaïveProxy وSSH وOpenVPN (ملفات .ovpn). تعمل إعدادات V2Ray وXray ولوحات 3X-UI كما هي — الصق رابط مشاركة أو رابط اشتراك وتترجمه الإضافة تلقائيًا إلى إعدادات المحرّك المناسب. يقبل كل محرّك TLS وReality وتدفّق XTLS vision؛ أمّا xhttp فهو لـ xray-core وحده.

## 🧩 كيف يعمل

لا تستطيع المتصفّحات تشغيل محرّك وكيل بنفسها. تقسّم الأجزاء الثلاثة العمل عبر حدود البيئة المعزولة — والسهم الذي يعبرها هو المكان الوحيد الذي تتدفّق فيه الرسائل.

```
  Browser                                    Your machine
  ┌──────────────────┐  native messaging   ┌──────────────────┐
  │ Noctis extension │ ◀─────────────────▶ │  noctis-host     │
  │ popup · panel    │   events · logs     │ (native helper)  │
  │ options          │                     └────────┬─────────┘
  └────────┬─────────┘                              │ spawn · config
           │                                        ▼
           │                                ┌──────────────────┐
           │  Chrome proxy → SOCKS/HTTP     │  proxy engine    │
           └───────────────────────────────▶│                  │
                                            └────────┬─────────┘
                                                     │ encrypted
                                                     ▼
                                            ┌──────────────────┐
                                            │  Proxy servers   │
                                            └──────────────────┘
```

يأتي Noctis بـ sing-box وxray-core وmihomo معًا. يشرف مكوّن محلي صغير على المحرّك في جهازك، ويختار Noctis ما يحتاجه كل خادم: يشغّل sing-box كل بروتوكول يقرؤه، وxray-core وحده يبني xhttp، وmihomo يكرّر مجموعة sing-box دون ShadowTLS. ولا ترسل الإضافة سوى قرارات التوجيه — لا الترافيك نفسه.

## 🧭 قواعد التوجيه

ملف التوجيه هو ثلاث مجموعات من القواعد وترتيب فحصها. تُظهر شرائح **Evaluation order** في شاشة الملف هذا الترتيب، ويمكن سحبها لإعادة ترتيبها.

| المجموعة | ما يحدث للمطابقة |
| --- | --- |
| **Direct** | يخرج عبر اتصالك الحقيقي متجاوزًا الوكيل. |
| **Proxy** | يخرج عبر السيرفر النشط. |
| **Block** | يُسقط الطلب. يعرض Noctis صفحة الحجب الخاصة به ويذكر القاعدة التي طابقت. |

المطابقة الأولى هي الفائزة، لذا يحسم الترتيب الحالات المتعارضة. بالترتيب الافتراضي `Direct → Proxy → Block` يخرج المضيف المذكور في Direct وBlock معًا اتصالًا مباشرًا.

تقبل كل مجموعة ثلاثة أنواع من المدخلات: **Domains** (`example.com`، `*.example.com`)، و**Geosite** (اسم فئة مثل `youtube` أو `ads`)، و**Geoip** (رمز دولة مثل `cn` أو نطاق CIDR).

ما لا يطابق أي مجموعة يخرج مباشرة. المجموعات تعمل في وضع Rules فقط: Global يمرر كل الترافيك عبر الوكيل، وDirect يتجاهل الوكيل تمامًا.

### متى تضيف شيئًا إلى Block

Block يسقط الترافيك بدل توجيهه: نطاقات الإعلانات والتتبع، ونقاط إرسال القياسات، وموقع لا تريد فتحه في هذا المتصفح. الملف الجديد يبدأ فارغًا، لأن Noctis لا يضيف قواعد من عنده. ولإسقاط الإعلانات أضِف عائلة `category-ads-all` إلى Block، وحقل Geosite يقترحها. وإذا حُجبت صفحة على غير المتوقع، تذكر صفحة الحجب اسم الملف والقاعدة وتتيح حذفها من هناك.

## 📥 التثبيت

تحتاج إضافة Noctis إلى مكوّن محلي صغير يعمل على جهازك. يشرف المكوّن المحلي على محرّك الوكيل — sing-box أو xray أو mihomo — الذي يقوم فعليًا بالتوكيل.

### قبل أن تبدأ

- متصفّح مبني على Chromium، الإصدار 120 أو أحدث (Chrome وChromium وEdge وBrave وArc وVivaldi وOpera وYandex Browser وHelium).
- نحو 100 ميغابايت من مساحة القرص الحرّة للمكوّن ومحرّكات الوكيل.
- دون صلاحيات مسؤول / root — يُثبَّت كل شيء داخل حساب المستخدم الخاص بك.

### ثبّت الإضافة

ثبّت Noctis من [Chrome Web Store](https://chromewebstore.google.com/detail/noctis/nmhobajopepdpihahepaddpdifdcenpn). افتح الإضافة بعد التثبيت — ستكتشف غياب المكوّن المحلي وتعرض نافذة إعداد بأمر من سطر واحد مُعبّأ مسبقًا لجهازك.

### شغّل مثبّت المكوّن المحلي

انسخ الأمر من نافذة إعداد المكوّن المحلي في الإضافة والصقه في الطرفية. معرّف الإضافة مُدرج مسبقًا، فلا حاجة إلى البحث عنه. يبدو الأمر هكذا:

مصدر المكوّن المحلي: <https://github.com/c0nn3ct-info/noctis>

**macOS**
```bash
curl -fsSL https://noctis.c0nn3ct.info/macos.sh | bash -s -- nmhobajopepdpihahepaddpdifdcenpn
```

**Linux**
```bash
curl -fsSL https://noctis.c0nn3ct.info/linux.sh | bash -s -- nmhobajopepdpihahepaddpdifdcenpn
```

**Windows (PowerShell)**
```powershell
$env:NOCTIS_EXT_ID='nmhobajopepdpihahepaddpdifdcenpn'; iwr -useb https://noctis.c0nn3ct.info/windows.ps1 | iex
```

يُنزّل المثبّت noctis-host ومحرّكات الوكيل (sing-box وxray وmihomo) إلى دليل بيانات المستخدم ويكتب بيان المراسلة الأصلية لكل متصفّح مدعوم.

في أول مرة تتواصل فيها الإضافة مع المكوّن المحلي، قد يعرض متصفّحك مطالبة مراسلة أصلية تظهر مرة واحدة — وافِق عليها.

### التشغيل الأول

افتح النافذة المنبثقة للإضافة، والصق رابط مشاركة `vless://` أو `ss://` أو `trojan://` (أو رابط اشتراك)، وبدّل الخادم النشط. يتحوّل شارة الحالة إلى الأخضر بمجرد أن يقبل المحرّك الترافيك.

### التحديث

أعد تشغيل الأمر ذي السطر الواحد لنظام تشغيلك — السكربت غير متأثّر بالتكرار وسيستبدل الملفات الثنائية الموجودة.

### إلغاء التثبيت

1. أزِل الإضافة من `chrome://extensions`.
2. احذف دليل بيانات Noctis:
   - macOS / Linux: `~/.local/share/noctis`
   - Windows: `%LOCALAPPDATA%\Noctis`

## ❓ الأسئلة الشائعة

**ما هو VLESS ولماذا استخدامه داخل المتصفّح؟**
VLESS بروتوكول وكيل خفيف من عائلة V2Ray/Xray. لا يحمل تشفيرًا خاصًا به — يتولّى TLS ذلك — لذا فهو سريع ويسهل تمويهه على أنه HTTPS عادي. استخدام VLESS عبر إضافة متصفّح يعني أن ترافيك المتصفّح وحده هو المُوكَّل؛ أمّا بقية نظام التشغيل فتبقى على اتصالك الحقيقي.

**كيف تختلف إضافة وكيل المتصفّح عن VPN؟**
تُنفِّق شبكة VPN كل تطبيق على نظامك عبر اتصال واحد وتحتاج عادةً إلى صلاحيات مسؤول. أمّا إضافة وكيل المتصفّح مثل Noctis فتوجّه المتصفّح فقط، ولا تتطلّب صلاحيات root أو مسؤول، وتتيح لك إبقاء Zoom وSteam وTelegram desktop والتورنت على شبكتك الحقيقية في الوقت نفسه.

**هل يدعم Noctis تقنية VLESS Reality؟**
نعم. ينقل Noctis معاملات Reality (Server Name وFingerprint وSNI وDest والمفتاح العام وShort ID) إلى المكوّن المحلي دون تغيير ويشغّل الخادم على محرّك يدعمها — يوفّر xray تدفّق XTLS-vision الكامل. الصق رابط مشاركة `vless://...flow=xtls-rprx-vision&security=reality` وتستورد الإضافة كل حقل.

**ما بروتوكولات الوكيل التي يدعمها Noctis؟**
VLESS وVMess وTrojan وShadowsocks وShadowsocksR وHysteria/2 وTUIC وWireGuard وAmneziaWG وAnyTLS وShadowTLS وSnell وMieru وNaïveProxy وOpenVPN وSSH وSOCKS وHTTP — عبر tcp أو ws أو grpc أو httpupgrade أو http أو xhttp أو mKCP أو QUIC، مع TLS أو Reality أو تدفّق XTLS vision. وتعمل روابط مشاركة V2Ray وXray كما هي.

**هل استخدام إضافة وكيل لـ Chrome آمن؟**
أكثر أمانًا من معظمها. لا يرسل Noctis أي شيء إلى مطوّره — لا تحليلات ولا قياس عن بُعد ولا إعدادات بعيدة. تبقى إعدادات الخوادم في تخزين المتصفّح. يعمل المكوّن المحلي دون صلاحيات مسؤول. تجد قائمة الصلاحيات الكاملة ومبرّراتها في [سياسة الخصوصية](./site/PRIVACY.md).

**هل يعمل Noctis على Windows وmacOS وLinux؟**
نعم — على المتصفّحات المبنية على Chromium في Windows وmacOS وLinux (Chrome وEdge وBrave وArc وVivaldi وOpera وYandex Browser وHelium). للمكوّن الأصلي سكربتات تثبيت من سطر واحد لكل منصّة.

**هل يمكنني استخدام رابط اشتراك لتحديث الخوادم تلقائيًا؟**
نعم. الصق رابط اشتراك مرة واحدة ويحدّثه Noctis وفق جدول زمني. تتحدّث قوائم الخوادم تلقائيًا؛ وتبقى التحديدات المثبّتة والنشطة عبر التحديثات.

**هل يساعد Noctis في تجاوز حجب المواقع؟**
Noctis في حدّ ذاته مجرّد عميل وكيل — يوجّه متصفّحك عبر أي خادم توفّره. إذا كان خادمك في منطقة يكون فيها الموقع الذي تريد الوصول إليه متاحًا، فإن Noctis يوجّهك إلى هناك. وهو لا يوفّر خوادم؛ أنت من توفّرها.

**هل يحظر Noctis تسريبات WebRTC؟**
نعم. مفتاح اختياري يحظر UDP خارج الوكيل كي لا يكشف WebRTC عنوان IP الحقيقي الخاص بك أثناء عمل الوكيل.

**كم يكلّف Noctis؟**
مجاني. الإضافة مجانية في Chrome Web Store والمكوّن المحلي مفتوح المصدر بترخيص MIT. أنت تدفع فقط مقابل خوادم الوكيل التي تختار استخدامها.

**ماذا يفعل قسم Block في ملف التوجيه؟**
يسقط Block الطلبات المطابقة بدل إرسالها إلى أي مكان: لا وكيل ولا اتصال مباشر. يعرض Noctis صفحة الحجب الخاصة به ويذكر القاعدة التي طابقت. السلسلة الكاملة في [قواعد التوجيه](#-قواعد-التوجيه).

## 🙏 شكر وتقدير

- **[sing-box](https://github.com/SagerNet/sing-box)** (GPL-3.0) و**[xray-core](https://github.com/XTLS/Xray-core)** (MPL-2.0) و**[mihomo](https://github.com/MetaCubeX/mihomo)** (GPL-3.0) — محرّكات الوكيل التي تقوم بكل التوجيه والتشفير الأصلي. Noctis سطح تحكّم؛ والمحرّك هو من يقوم بالعمل الفعلي، ويختار Noctis المحرّك المناسب لكل خادم.
- **[V2Ray](https://github.com/v2fly/v2ray-core)** و**[Xray](https://github.com/XTLS/Xray-core)** — تصاميم البروتوكولات الأصلية (VLESS وVMess وReality) التي يتحدّث بها Noctis.

## ⚖️ الجوانب القانونية

- الترخيص — EULA مملوك: انظر [LICENSE](./site/LICENSE.md) أو <https://noctis.c0nn3ct.info/ar/license/>.
- الخصوصية — انظر [PRIVACY](./site/PRIVACY.md) أو <https://noctis.c0nn3ct.info/ar/privacy/>.
- المكوّن المحلي — بترخيص MIT: انظر <https://github.com/c0nn3ct-info/noctis>.
- محرّكات الوكيل — sing-box (GPL-3.0) وxray-core (MPL-2.0) وmihomo (GPL-3.0)، يُعاد توزيع كلٍّ منها بترخيصه الأصلي.
