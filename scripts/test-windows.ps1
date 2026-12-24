# Проверяет Laz на настоящей Windows: ставит службу, поднимает туннель к серверу на этой же машине,
# проверяет маршруты, kill switch, DNS, падение службы и удаление. Нужны права администратора.
$ErrorActionPreference = 'Stop'
Set-Location "$PSScriptRoot\.."
$b = "$PWD\build\windows-test"
New-Item -ItemType Directory -Force $b | Out-Null
$env:CGO_ENABLED = 0
go build -o "$b\lazsign.exe" .\cmd\lazsign
$pubkey = & "$b\lazsign.exe" pub "$b\sign.key"
function Build($dir, $version) {
  New-Item -ItemType Directory -Force $dir | Out-Null
  go build -ldflags "-X main.version=$version -X main.updateKey=$pubkey" -o "$dir\laz.exe" .\cmd\laz; if ($LASTEXITCODE) { exit 1 }
  Copy-Item build\xray-windows-amd64\* $dir -Include xray.exe, wintun.dll, geoip.dat, geosite.dat
}
Build $b '0.0.1'; Build "$b\new" '0.0.2'
& "$b\lazsign.exe" sign "$b\sign.key" "$b\new" '0.0.2'; if ($LASTEXITCODE) { exit 1 }
$laz = "$b\laz.exe"; $svcdir = "$env:ProgramFiles\Laz\service"
# Если уйти с включённым kill switch, сервер сборки останется без сети и зависнет.
function Clean { & $laz down *> $null; & $laz uninstall; Get-Process xray, laz -ErrorAction SilentlyContinue | Stop-Process -Force }
trap { Write-Host "ОШИБКА: $_ $($_.InvocationInfo.PositionMessage)"; & $laz logs; Clean; exit 1 }
function Ok($m) { Write-Host "ок: $m" }
$failed = 0
function Fatal($m) {
  Bad $m; route print -4; Get-Content "$b\srv.log" -Tail 10 -ErrorAction SilentlyContinue
  Get-WinEvent -LogName System -MaxEvents 15 | Format-Table TimeCreated, Message -Wrap
  Clean; exit 1
}
# Ошибку записываем и идём дальше: один прогон должен показать всё, что сломано.
function Bad($m) {
  $script:failed++
  Write-Host "ОШИБКА: $m"; & $laz status; & $laz logs | Select-Object -Last 8
  Get-Content "$b\access.log" -Tail 8 -ErrorAction SilentlyContinue
}
function Web($url, [string[]]$more) { curl.exe -s -m 15 -o NUL @more $url; return $LASTEXITCODE -eq 0 }
function WaitOn { foreach ($i in 1..100) { if ((& $laz status 2>$null) -match 'VPN подключён') { return $true }; Start-Sleep -Milliseconds 300 }; return $false }
[Console]::OutputEncoding = [Text.Encoding]::UTF8

$r = Get-NetRoute -DestinationPrefix 0.0.0.0/0 | Sort-Object { $_.RouteMetric + $_.InterfaceMetric } | Select-Object -First 1
$ip = (Get-NetIPAddress -InterfaceIndex $r.ifIndex -AddressFamily IPv4)[0].IPAddress
# Сервер стоит на этой же машине, поэтому ему нужен свой путь наружу: kill switch закрывает системный DNS,
# а маршрут до сайта маскировки Reality иначе замкнулся бы в туннель.
$mask = (Resolve-DnsName www.cloudflare.com -Type A | Where-Object IPAddress)[0].IPAddress
New-NetRoute -DestinationPrefix "$mask/32" -InterfaceIndex $r.ifIndex -NextHop $r.NextHop -PolicyStore ActiveStore | Out-Null
# У серверов сборки DNS с особым маршрутом мимо туннеля, ставим обычный.
Set-DnsClientServerAddress -InterfaceIndex $r.ifIndex -ServerAddresses 1.1.1.1
$before = (Get-NetRoute -AddressFamily IPv4 | ForEach-Object DestinationPrefix | Sort-Object) -join ' '
& $laz install (& $laz whoami); if ($LASTEXITCODE) { Fatal 'установка службы' }
foreach ($i in 1..50) { & $laz status *> $null; if (!$LASTEXITCODE) { break }; Start-Sleep -Milliseconds 200 }
if ($LASTEXITCODE) { Fatal 'служба не отвечает' }; Ok 'служба установлена и отвечает'

$keys = & "$b\xray.exe" x25519
$priv = ($keys[0] -split ': *')[1]; $pub = ($keys[1] -split ': *')[1]; $id = '11111111-2222-3333-4444-555555555555'
@{ log = @{ loglevel = 'warning'; access = "$b\access.log" }
  inbounds = @(@{ port = 8443; listen = $ip; protocol = 'vless'
    settings = @{ decryption = 'none'; clients = @(@{ id = $id; flow = 'xtls-rprx-vision' }) }
    streamSettings = @{ network = 'raw'; security = 'reality'; realitySettings = @{ target = "${mask}:443"; serverNames = @('www.cloudflare.com'); privateKey = $priv; shortIds = @('ab') }; sockopt = @{ interface = $r.InterfaceAlias } } })
  dns = @{ servers = @('1.1.1.1') }
  outbounds = @(@{ protocol = 'freedom'; streamSettings = @{ sockopt = @{ interface = $r.InterfaceAlias; domainStrategy = 'UseIPv4' } } })
} | ConvertTo-Json -Depth 9 | Out-File "$b\srv.json" -Encoding ascii
# Сервер запускаем тем же xray.exe, что и служба: только ему kill switch разрешает выход.
$srv = Start-Process "$svcdir\xray.exe" "run -c `"$b\srv.json`"" -PassThru -NoNewWindow -RedirectStandardOutput "$b\srv.log"
Start-Sleep 2
"vless://${id}@${ip}:8443?type=tcp&security=reality&sni=www.cloudflare.com&pbk=$pub&sid=ab&flow=xtls-rprx-vision#t" | & $laz add | Out-Null
& $laz up | Out-Null
if (!(WaitOn)) { Fatal 'подключение' }
if ((& $laz status) -match 'kill switch включён') { Ok 'подключён, kill switch включён' } else { Bad 'kill switch' }
Write-Host '-- диагностика'
curl.exe -s -m 6 -o NUL -w 'по адресу 1.1.1.1: %{http_code} %{errormsg}\n' https://1.1.1.1
nslookup -timeout=4 www.wikipedia.org 1.1.1.1 2>&1 | Select-Object -Last 3
Resolve-DnsName www.wikipedia.org -Type A -QuickTimeout -ErrorAction Continue 2>&1 | Out-String | Write-Host
Get-DnsClientServerAddress -AddressFamily IPv4 | Format-Table InterfaceAlias, ServerAddresses | Out-String | Write-Host
Write-Host '-- конец диагностики'
if (Web 'https://www.wikipedia.org') { Ok 'сайт открывается' } else { Bad 'сайт через VPN' }
if (Select-String wikipedia "$b\access.log" -Quiet) { Ok 'трафик пришёл на сервер' } else { Bad 'трафик мимо сервера' }
if (Web 'https://1.0.0.1' @('--interface', $ip, '-m', '5')) { Bad 'kill switch пропустил мимо туннеля' } else { Ok 'мимо туннеля не пройти' }
if (!(Web 'https://ya.ru')) { Bad 'ya.ru' }
if (Select-String 'ya\.ru' "$b\access.log" -Quiet) { Bad 'ya.ru пошёл через сервер' } else { Ok 'ya.ru идёт напрямую' }
$dns = & $laz dns on; if ($dns -match 'DNS защищён') { Ok 'защита DNS включилась' } else { Start-Sleep 4; if ((& $laz status) -match 'DNS защищён') { Ok 'защита DNS включилась' } else { Bad 'защита DNS' } }
if ((Resolve-DnsName www.debian.org -Type A).IPAddress) { Ok 'имена находятся через защиту DNS' } else { Bad 'имена' }

Stop-Process -Name laz -Force; Start-Sleep -Milliseconds 300
if (Web 'https://1.0.0.1' @('--interface', $ip, '-m', '3')) { Bad 'после падения службы kill switch снялся' } else { Ok 'падение службы не открывает сеть' }
if (WaitOn) { Ok 'после падения служба и VPN вернулись сами' } else { Bad 'возврат после падения' }
& $laz update "$b\new"; if ($LASTEXITCODE) { Bad 'обновление' }
Start-Sleep 2
if ((WaitOn) -and (& "$svcdir\laz.exe" version) -eq '0.0.2') { Ok 'служба обновилась сама, VPN вернулся' } else { Bad 'возврат после обновления' }
& $laz down | Out-Null
$after = (Get-NetRoute -AddressFamily IPv4 | ForEach-Object DestinationPrefix | Sort-Object) -join ' '
if ($before -eq $after) { Ok 'маршруты вернулись' } else { Bad "маршруты: было $before, стало $after" }
if (Web 'https://1.0.0.1' @('--interface', $ip)) { Ok 'без VPN сеть работает' } else { Bad 'сеть после отключения' }
if (Get-DnsClientNrptRule | Where-Object Name -eq '{6C617A03-4C61-4A7A-9D51-2F6B0C7E13A4}') { Bad 'правило DNS осталось' }
$srv | Stop-Process -Force
& $laz uninstall; if ($LASTEXITCODE -or (Get-Service Laz -ErrorAction SilentlyContinue)) { Bad 'удаление' } else { Ok 'служба удалена' }
if ($failed) { Write-Host "Всего ошибок: $failed"; exit 1 }
