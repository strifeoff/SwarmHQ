#Requires -Version 7.0
# Render the local developer manual. No downloads, no config files.
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$source = Join-Path $root 'docs/guide.md'
$target = Join-Path $root 'build/Agentum.html'
$body = (ConvertFrom-Markdown -Path $source).Html
# Keep the stable Markdown anchors on the chapter headings.
$body = $body -replace '<p><a id="([\w-]+)"></a></p>\s*<h2[^>]*>', '<h2 id="$1">'
$body = $body -replace '<h2[^>]*>Как читать</h2>', '<h2 id="contents">Как читать</h2>'
$body = $body -replace '<h3[^>]*>', '<h3>'
$headings = [regex]::Matches($body, '<h2 id="([\w-]+)">(.+?)</h2>')
if (!$headings.Count) { throw 'No chapters rendered' }
$nav = foreach ($h in $headings) {
    $id = $h.Groups[1].Value
    $label = $h.Groups[2].Value -replace '^\d+\.\s*', ''
    '<a href="#' + $id + '">' + $label + '</a>'
}
# Output lives one level below root, just like docs/guide.md.
$body = $body -replace 'href="(?!#|\.\./|\w+:)([^"]+)"', 'href="../docs/$1"'
foreach ($link in [regex]::Matches($body,'href="([^"]+)"')) {
    $url = $link.Groups[1].Value
    if ($url.StartsWith('#')) {
        if (!$body.Contains('id="' + $url.Substring(1) + '"')) { throw "Unknown anchor $url" }
    } elseif ($url.StartsWith('../')) {
        $path = Join-Path (Split-Path $source) $url.Split('#')[0]
        if (!(Test-Path -LiteralPath $path -PathType Leaf)) { throw "Missing reference $url" }
    }
}
$body = $body.Replace('<table>','<div class="table"><table>').Replace('</table>','</table></div>')
$template = @'
<!doctype html>
<html lang="ru">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Agentum · Руководство разработчика</title>
<style>
*{box-sizing:border-box}
:root{--ink:#17283d;--teal:#086654;--rule:#d8e1e9;--tint:#edf5f5;--side:305px}
body{margin:0;color:var(--ink);background:#fff;font:17px/1.65 "Segoe UI",Arial,sans-serif}
aside{background:#102336;color:#fff;position:fixed;inset:0 auto 0 0;width:var(--side);display:flex;flex-direction:column;padding:24px 12px 12px}
.brand{font-size:23px;font-weight:700;letter-spacing:-.7px;padding:0 12px 16px}
.brand b{color:#71e1c4;margin-right:10px}
input{display:block;width:100%;border:1px solid #53697c;background:#1a344a;color:white;padding:11px 12px;border-radius:8px;font:inherit;font-size:15px}
input::placeholder{color:#cedce8}
nav{margin-top:14px;overflow:auto;scrollbar-color:#50687b transparent;scrollbar-width:thin}
nav a{display:flex;gap:12px;padding:9px 11px;text-decoration:none;color:#d9e5ee;border-radius:6px;line-height:1.35;font-size:14px}
nav a span{color:#83bdc6;font:12px/1.65 Consolas,monospace}
nav a.active,nav a:hover,nav a:focus-visible{color:white;background:#235064}
nav a.active span{color:#84f7d0}
[hidden]{display:none!important}
#info{font-size:13px;color:#99c9cf;padding:7px 4px 0}
main{margin-left:var(--side);padding:44px clamp(22px,5vw,95px) 140px;max-width:1300px;overflow-wrap:anywhere}
article{max-width:1010px;margin:auto}
header{display:flex;justify-content:space-between;align-items:center;color:var(--teal);font-size:12px;font-weight:700;letter-spacing:1.6px}
button{color:inherit;background:#f5faf9;border:1px solid #b5cdc8;padding:8px 12px;border-radius:6px;font:600 14px "Segoe UI",sans-serif;cursor:pointer}
h1,h2,h3{line-height:1.21;letter-spacing:-.03em;text-wrap:balance}
h1{font-size:clamp(35px,4vw,55px);max-width:820px;margin:32px 0}
h2{font-size:clamp(26px,3vw,34px);margin:65px 0 22px;border-top:2px solid #b0d1cb;padding-top:30px;scroll-margin-top:12px}
h3{font-size:22px;margin:37px 0 16px}
p,li{max-width:88ch}
li{margin:8px 0}
a{color:var(--teal);text-underline-offset:3px}
a:hover{text-decoration-thickness:2px}
code{font: .89em/1.45 Consolas,monospace;color:#164e62;background:#edf3f7;padding:.12em .26em;border-radius:4px}
pre{overflow:auto;background:#102336;color:#dcf6ef;border-radius:10px;padding:20px;font-size:15px;tab-size:4}
pre code{color:inherit;background:none;padding:0;white-space:pre}
.table{overflow:auto;border:1px solid var(--rule);border-radius:9px;margin:22px 0}
table{width:100%;border-collapse:collapse;font-size:15px;line-height:1.52;min-width:560px}
td,th{padding:13px 15px;text-align:left;vertical-align:top}
th{background:var(--tint);color:#144d47}
td{border-top:1px solid var(--rule)}
tr:nth-child(even){background:#f8fafc}
td:first-child{width:23%;font-weight:600}
#top{position:fixed;bottom:15px;right:17px;background:#086654;color:white;border:0}
@media(max-width:860px){aside{position:relative;width:auto;padding:12px 18px}.brand{padding:0 0 10px}nav{max-height:24vh}main{margin:0;padding:24px 17px 80px}body{font-size:16px}header{font-size:10px}}
@media print{aside,button,header{display:none}main{margin:0;padding:0}body,table{font-size:10pt}h1{font-size:24pt}h2{font-size:18pt;break-before:page;border:0;margin:0}h3{break-after:avoid}pre,pre code{white-space:pre-wrap;overflow-wrap:anywhere;color:black;background:white;font-size:8pt}pre,tr{break-inside:avoid}.table{overflow:visible}table{min-width:0}a{color:inherit}}
</style>
</head>
<body>
<aside>
<div class="brand"><b>◈</b>Agentum</div>
<input type="search" aria-label="Поиск по тексту разделов" placeholder="Поиск в руководстве   Ctrl K" id="query">
<div id="info" role="status"></div>
<nav aria-label="Оглавление">@@NAV@@</nav>
</aside>
<main><article>
<header>SWARMHQ &nbsp; / &nbsp; РАЗРАБОТКА <button onclick="window.print()">Печать / PDF</button></header>
@@BODY@@
</article></main>
<button id="top" onclick="window.scrollTo(0,0)" aria-label="В начало">Наверх ↑</button>
<script>
const q=document.getElementById('query'),info=document.getElementById('info');
const sections=Array.from(document.querySelectorAll('nav a'),(link,index)=>{
  const heading=document.getElementById(link.hash.slice(1));
  let content=heading.textContent;
  for(let n=heading.nextElementSibling;n&&n.tagName!=='H2';n=n.nextElementSibling) content+=' '+n.textContent;
  const number=document.createElement('span');
  number.textContent=index?String(index).padStart(2,'0'):'↗';
  link.prepend(number);
  return {link,heading,text:content.toLowerCase().replace(/ё/g,'е')};
});
function search(){
  const words=q.value.trim().toLowerCase().replace(/ё/g,'е').split(/\s+/);
  const hits=sections.filter(s=>!(s.link.hidden=!words.every(w=>s.text.includes(w))));
  info.textContent=q.value?'Найдено разделов · '+hits.length:'';
  return hits;
}
q.addEventListener('input',search);
document.addEventListener('keydown',e=>{
  if((e.ctrlKey||e.metaKey)&&e.key.toLowerCase()==='k'){e.preventDefault();q.focus();q.select()}
  if(e.target!==q)return;
  if(e.key==='Escape'){q.value='';search();q.blur()}
  if(e.key==='Enter'){const [hit]=search();if(hit)hit.link.click()}
});
let active;
function sync(){
  const section=sections.filter(s=>s.heading.getBoundingClientRect().top<=85).pop()||sections[0];
  if(section===active)return;
  if(active)active.link.classList.remove('active');
  active=section;active.link.classList.add('active');
  const nav=active.link.parentNode,offset=active.link.getBoundingClientRect().top-nav.getBoundingClientRect().top;
  if(!q.value&&(offset<0||offset+active.link.offsetHeight>nav.clientHeight))nav.scrollTop+=offset-60;
}
window.addEventListener('scroll',sync,{passive:true});sync();
</script>
</body></html>
'@
$html = $template.Replace('@@NAV@@', ($nav -join [Environment]::NewLine)).Replace('@@BODY@@', $body)
[void][IO.Directory]::CreateDirectory((Split-Path $target))
[IO.File]::WriteAllText($target, $html, [Text.UTF8Encoding]::new($false))
Write-Output $target
