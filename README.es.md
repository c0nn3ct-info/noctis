[English](./README.md) · [Русский](./README.ru.md) · [Español](./README.es.md) · [中文](./README.zh-CN.md) · [فارسی](./README.fa.md) · [العربية](./README.ar.md)

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./site/media/logo-dark.png">
    <img alt="Noctis" src="./site/media/logo-light.png" width="120">
  </picture>
</p>

<p align="center"><strong>Cliente proxy para sing-box, xray-core y mihomo</strong></p>
<p align="center"><em>Tus propios servidores VLESS, Trojan, Shadowsocks y WireGuard, desde el navegador.</em></p>

<p align="center">
  <a href="https://chromewebstore.google.com/detail/noctis/nmhobajopepdpihahepaddpdifdcenpn"><img src="https://img.shields.io/chrome-web-store/v/nmhobajopepdpihahepaddpdifdcenpn?label=Chrome%20Web%20Store&color=4285F4" alt="Chrome Web Store"></a>
  <a href="./site/LICENSE.md"><img src="https://img.shields.io/badge/license-EULA-blue" alt="Licencia: EULA"></a>
  <a href="https://github.com/c0nn3ct-info/noctis"><img src="https://img.shields.io/badge/helper-MIT-green" alt="Componente local: MIT"></a>
  <a href="https://noctis.c0nn3ct.info"><img src="https://img.shields.io/badge/site-noctis.c0nn3ct.info-7c3aed" alt="Sitio web"></a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./site/media/demo-es-dark.gif">
    <img alt="Noctis demo" src="./site/media/demo-es-light.gif" width="720">
  </picture>
</p>

> [!IMPORTANT]
> Noctis enruta el navegador en el que está instalado, no toda la máquina: el resto de tu sistema operativo se queda en su propia conexión. La extensión es gratuita bajo una EULA propietaria; el componente nativo es de código abierto (MIT).

Noctis es un cliente proxy gratuito para VLESS, VMess, Trojan, Shadowsocks, Hysteria2, TUIC, WireGuard y más. Guarda tus servidores, tus suscripciones y tus reglas de enrutamiento, y arranca el motor que necesita cada servidor. Hoy se distribuye como extensión de Chrome con un componente local: la extensión es el panel de control y el componente supervisa el motor.

## ✨ Funciones

- **Tres motores, uno por servidor** — sing-box, xray-core y mihomo vienen juntos y Noctis elige el que necesita cada servidor: sing-box ejecuta todos los protocolos que lee, xray-core es el único que construye xhttp y mihomo repite el conjunto de sing-box sin ShadowTLS.
- **Servidores desde enlaces de compartir, QR o URL de suscripción** — Pega `vless://`, `vmess://`, `trojan://`, `ss://`, `hysteria2://`, `tuic://`, `wireguard://` — o escanea un código QR. Las URL de suscripción se actualizan automáticamente según un horario.
- **Enrutamiento por reglas** — Coincidencia por dominio, GeoSite o GeoIP. Cada regla enruta a proxy, directo o bloqueo.
- **Tres modos de enrutamiento** — Global envía todo a través del proxy. Rules solo enruta las coincidencias. Direct lo omite por completo.
- **Comprobaciones de estado + conmutación automática** — Sondeos de latencia en segundo plano; ping manual con un toque por servidor. Los servidores que fallan salen de la ruta activa.
- **Lista de servidores fijados** — Mantén tres favoritos en la parte superior de la ventana emergente. Cambia el servidor activo sin abrir el panel completo.
- **Flujo de registros en vivo** — La salida stdout y stderr del motor de proxy se transmite a la extensión. Diagnostica problemas de conexión sin salir del navegador.
- **Copia de seguridad y traslado** — Exporta servidores, suscripciones, perfiles y ajustes a un solo archivo JSON, e impórtalo de vuelta. Un perfil de enrutamiento se guarda además en su propio archivo, así un conjunto de reglas pasa de un navegador o un equipo a otro sin volver a escribirlo.
- **Protección contra fugas de WebRTC** — Un interruptor opcional bloquea el UDP fuera del proxy para que WebRTC no pueda revelar tu IP real.
- **Bloqueo de anuncios y rastreadores en una regla** — La familia `category-ads-all` aparece en las sugerencias del campo Geosite. Añádela al grupo Block y el perfil descartará anuncios y rastreadores.

## 🔌 Protocolos de proxy compatibles

`VLESS` · `VLESS Reality` · `VMess` · `Trojan` · `Shadowsocks` · `Hysteria/2` · `TUIC` · `WireGuard` · `AnyTLS` · `ShadowTLS` · `ShadowsocksR` · `AmneziaWG` · `Snell` · `Mieru` · `NaïveProxy` · `OpenVPN` · `SSH`

Noctis admite VLESS (incluido VLESS Reality), VMess, Trojan, Shadowsocks, ShadowsocksR, Hysteria2, TUIC, WireGuard, AmneziaWG, AnyTLS, ShadowTLS, Snell, Mieru, NaïveProxy, SSH y OpenVPN (archivos .ovpn). Las configuraciones de los paneles V2Ray, Xray y 3X-UI funcionan tal cual — pega un enlace de compartir o una URL de suscripción y la extensión la traduce automáticamente a la configuración del motor correspondiente. Cualquier motor acepta TLS, Reality y el flujo XTLS vision; xhttp es exclusivo de xray-core.

## 🧩 Cómo funciona

Los navegadores no pueden ejecutar por sí solos un motor de proxy. Tres piezas reparten el trabajo a través de la frontera del sandbox — y la flecha que la cruza es el único lugar por donde fluyen los mensajes.

```
  Navegador                                  Tu equipo
  ┌──────────────────┐  native messaging   ┌────────────────────┐
  │ Extensión        │ ◀─────────────────▶ │  noctis-host       │
  │ Noctis           │   eventos · logs    │ (componente local) │
  │ popup · panel    │                     └────────┬───────────┘
  └────────┬─────────┘                              │ arranque · config
           │                                        ▼
           │                                ┌──────────────────┐
           │  Chrome proxy → SOCKS/HTTP     │  motor de proxy  │
           └───────────────────────────────▶│                  │
                                            └────────┬─────────┘
                                                     │ cifrado
                                                     ▼
                                            ┌──────────────────┐
                                            │ Servidores proxy │
                                            └──────────────────┘
```

Noctis incluye sing-box, xray-core y mihomo a la vez. Un pequeño componente nativo supervisa el motor en tu equipo y Noctis elige el que necesita cada servidor: sing-box ejecuta todos los protocolos que Noctis lee, xray-core es el único que construye xhttp y mihomo repite el conjunto de sing-box sin ShadowTLS. La extensión solo envía decisiones de enrutamiento, nunca tráfico en bruto.

## 🧭 Reglas de enrutamiento

Un perfil de enrutamiento son tres grupos de reglas y el orden en que se comprueban. Los chips de **Evaluation order** en la pantalla del perfil muestran ese orden y se pueden arrastrar.

| Grupo | Qué ocurre con una coincidencia |
| --- | --- |
| **Direct** | Sale por tu conexión real, sin pasar por el proxy. |
| **Proxy** | Sale por el servidor activo. |
| **Block** | La petición se descarta. Noctis muestra su página de bloqueo e indica la regla que coincidió. |

Gana la primera coincidencia, así que el orden resuelve los conflictos. Con el orden por defecto `Direct → Proxy → Block`, un host que aparece en Direct y en Block sale directo.

Cada grupo admite tres tipos de entradas: **Domains** (`example.com`, `*.example.com`), **Geosite** (un nombre de categoría como `youtube` o `ads`), **Geoip** (un código de país como `cn`, o un rango CIDR).

Lo que no coincide con ningún grupo sale directo. Los grupos solo se aplican en el modo Rules: Global envía todo el tráfico por el proxy y Direct lo omite por completo.

### Cuándo añadir algo a Block

Block descarta el tráfico en lugar de enrutarlo: dominios de publicidad y rastreadores, puntos de telemetría, un sitio que no quieres abrir en este navegador. Un perfil nuevo empieza vacío, porque Noctis no añade reglas propias. Para descartar anuncios, añade la familia `category-ads-all` a Block; el campo Geosite la ofrece como sugerencia. Si una página aparece bloqueada por sorpresa, la página de bloqueo nombra el perfil y la regla, y permite eliminarla desde ahí.

## 📥 Instalación

La extensión Noctis necesita un pequeño componente local ejecutándose en tu equipo. El componente local supervisa el motor de proxy —sing-box, xray o mihomo— que realmente hace el proxy.

### Antes de empezar

- Un navegador basado en Chromium, versión 120 o más reciente (Chrome, Chromium, Edge, Brave, Arc, Vivaldi, Opera, Yandex Browser, Helium).
- Unos 100 MB de disco libre para el componente local y los motores de proxy.
- Sin permisos de administrador / root — todo se instala en tu cuenta de usuario.

### Instala la extensión

Instala Noctis desde [Chrome Web Store](https://chromewebstore.google.com/detail/noctis/nmhobajopepdpihahepaddpdifdcenpn). Abre la extensión tras instalarla — detectará que falta el componente local y mostrará un diálogo de configuración con un comando ya rellenado para tu equipo.

### Ejecuta el instalador del componente local

Copia el comando del diálogo Configurar componente local de la extensión y pégalo en tu terminal. El ID de la extensión ya está incluido; no necesitas buscarlo. Como referencia, el comando tiene este aspecto:

Código fuente del componente local: <https://github.com/c0nn3ct-info/noctis>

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

El instalador descarga noctis-host y los motores de proxy (sing-box, xray, mihomo) en tu directorio de datos de usuario y escribe un manifiesto de native-messaging para cada navegador compatible.

La primera vez que la extensión se comunica con el componente local, tu navegador puede mostrar un aviso único de native-messaging — apruébalo.

### Primer arranque

Abre la ventana emergente de la extensión, pega un enlace de conexión `vless://`, `ss://` o `trojan://`, o una URL de suscripción, y activa el servidor. El indicador de estado se vuelve verde cuando el motor empieza a aceptar tráfico.

### Actualización

Vuelve a ejecutar el comando de una línea para tu sistema operativo — el script es idempotente y reemplazará los binarios existentes.

### Desinstalación

1. Elimina la extensión desde `chrome://extensions`.
2. Borra el directorio de datos de Noctis:
   - macOS / Linux: `~/.local/share/noctis`
   - Windows: `%LOCALAPPDATA%\Noctis`

## ❓ Preguntas frecuentes

**¿Qué es VLESS y por qué usarlo en un navegador?**
VLESS es un protocolo de proxy ligero de la familia V2Ray/Xray. No lleva cifrado propio —de eso se encarga TLS—, por lo que es rápido y fácil de disfrazar como HTTPS normal. Usar VLESS a través de una extensión de navegador significa que solo se proxea el tráfico del navegador; el resto de tu sistema operativo se queda en tu conexión real.

**¿En qué se diferencia una extensión proxy de navegador de una VPN?**
Una VPN tuneliza todas las aplicaciones de tu sistema a través de una única conexión y normalmente necesita permisos de administrador. Una extensión proxy de navegador como Noctis solo enruta el navegador, no requiere root ni administrador, y te permite mantener Zoom, Steam, Telegram para escritorio y los torrents en tu red real al mismo tiempo.

**¿Noctis admite VLESS Reality?**
Sí. Noctis pasa los parámetros de Reality (Server Name, Fingerprint, SNI, Dest, clave pública, short ID) al componente local sin modificarlos y ejecuta el servidor en un motor que los admite — xray ofrece el flujo XTLS-vision completo. Pega un enlace de compartir `vless://...flow=xtls-rprx-vision&security=reality` y la extensión importa todos los campos.

**¿Qué protocolos de proxy admite Noctis?**
VLESS, VMess, Trojan, Shadowsocks, ShadowsocksR, Hysteria/2, TUIC, WireGuard, AmneziaWG, AnyTLS, ShadowTLS, Snell, Mieru, NaïveProxy, OpenVPN, SSH, SOCKS y HTTP — sobre tcp, ws, grpc, httpupgrade, http, xhttp, mKCP o QUIC, con TLS, Reality o el flujo XTLS vision. Los enlaces de V2Ray y Xray funcionan tal cual.

**¿Es seguro usar una extensión proxy de Chrome?**
Más segura que la mayoría. Noctis no envía nada a su desarrollador — ni analíticas, ni telemetría, ni configuración remota. Las configuraciones de servidor se quedan en el almacenamiento del navegador. El componente local se ejecuta sin permisos de administrador. La lista completa de permisos y su justificación están en la [política de privacidad](./site/PRIVACY.md).

**¿Noctis funciona en Windows, macOS y Linux?**
Sí — en navegadores basados en Chromium en Windows, macOS y Linux (Chrome, Edge, Brave, Arc, Vivaldi, Opera, Yandex Browser, Helium). El componente local tiene scripts de instalación de una línea para cada plataforma.

**¿Puedo usar una URL de suscripción para actualizar los servidores automáticamente?**
Sí. Pega una URL de suscripción una vez y Noctis la actualiza según un horario. Las listas de servidores se actualizan automáticamente; las selecciones fijadas y la activa sobreviven a las actualizaciones.

**¿Noctis ayuda a sortear los bloqueos de sitios web?**
Noctis en sí solo es un cliente de proxy — enruta tu navegador a través del servidor que tú le indiques. Si tu servidor está en una región donde el sitio al que quieres acceder está disponible, Noctis te lleva allí. No proporciona servidores; tú los aportas.

**¿Noctis bloquea las fugas de WebRTC?**
Sí. Un interruptor opcional bloquea el UDP fuera del proxy para que WebRTC no pueda revelar tu IP real mientras el proxy está activo.

**¿Cuánto cuesta Noctis?**
Es gratis. La extensión es gratuita en Chrome Web Store y el componente local es de código abierto bajo MIT. Solo pagas por los servidores proxy que decidas usar.

**¿Qué hace la sección Block de un perfil de enrutamiento?**
Block descarta las peticiones que coinciden en lugar de enviarlas a algún sitio: ni proxy ni conexión directa. Noctis muestra su página de bloqueo e indica la regla que coincidió. La cadena completa está en [Reglas de enrutamiento](#-reglas-de-enrutamiento).

## 🙏 Agradecimientos

- **[sing-box](https://github.com/SagerNet/sing-box)** (GPL-3.0), **[xray-core](https://github.com/XTLS/Xray-core)** (MPL-2.0) y **[mihomo](https://github.com/MetaCubeX/mihomo)** (GPL-3.0) — los motores de proxy que se encargan de todo el enrutamiento y el cifrado upstream. Noctis es una superficie de control; el trabajo de verdad lo hace el motor, y Noctis elige el adecuado para cada servidor.
- **[V2Ray](https://github.com/v2fly/v2ray-core)** y **[Xray](https://github.com/XTLS/Xray-core)** — los diseños de protocolo originales (VLESS, VMess, Reality) que Noctis habla.

## ⚖️ Información legal

- Licencia — EULA propietaria: consulta [LICENSE](./site/LICENSE.md) o <https://noctis.c0nn3ct.info/es/license/>.
- Privacidad — consulta [PRIVACY](./site/PRIVACY.md) o <https://noctis.c0nn3ct.info/es/privacy/>.
- Componente local — con licencia MIT: consulta <https://github.com/c0nn3ct-info/noctis>.
- Motores de proxy — sing-box (GPL-3.0), xray-core (MPL-2.0) y mihomo (GPL-3.0), cada uno redistribuido bajo su licencia upstream.
