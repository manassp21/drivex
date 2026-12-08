$base = "http://localhost:8080"
$tmp = $env:TEMP
$jar1 = "$tmp\drivex-jar1.txt"; $jar2 = "$tmp\drivex-jar2.txt"
$jar3 = "$tmp\drivex-jar3.txt"; $jar4 = "$tmp\drivex-jar4.txt"
Remove-Item $jar1, $jar2, $jar3, $jar4 -ErrorAction SilentlyContinue
$bodyFile = "$tmp\drivex-body.json"
$email = "r$(Get-Random)@t.com"
Set-Content -Path $bodyFile -Value ('{"email":"' + $email + '","password":"Passw0rd!x"}') -Encoding ascii
$fail = 0

function Http {
  param([string[]]$CurlArgs)
  Start-Sleep -Milliseconds 1300
  & curl.exe -s -o NUL -w "%{http_code}" @CurlArgs
}
function Check($name, $want, $got) {
  if ("$got" -eq "$want") { "PASS  $name ($got)" } else { "FAIL  $name (want $want, got $got)"; $script:fail++ }
}
$json = @("-H", "Content-Type: application/json", "-d", "@$bodyFile")

Check "register"                          201 (Http (@("-X","POST","$base/api/users/register") + $json))
Check "login sets a session"              200 (Http (@("-X","POST","$base/api/users/login","-c",$jar1) + $json))

""; "cookie after login (want #HttpOnly_ prefix and path /api/auth):"
Get-Content $jar1 | Where-Object { $_ -match "refresh_token" } | ForEach-Object { $_ -replace "(refresh_token\s+)\S+", '$1<hidden>' }
""
Copy-Item $jar1 $jar2

Check "refresh rotates the token"         200 (Http @("-X","POST","$base/api/auth/refresh","-b",$jar1,"-c",$jar1))
Check "replaying the OLD token rejected"  401 (Http @("-X","POST","$base/api/auth/refresh","-b",$jar2))
Check "whole session revoked after replay" 401 (Http @("-X","POST","$base/api/auth/refresh","-b",$jar1,"-c",$jar1))
Check "no cookie at all"                  401 (Http @("-X","POST","$base/api/auth/refresh"))

Check "login again"                       200 (Http (@("-X","POST","$base/api/users/login","-c",$jar3) + $json))
Copy-Item $jar3 $jar4
Check "logout"                            204 (Http @("-X","POST","$base/api/auth/logout","-b",$jar3,"-c",$jar3))
Check "token dead after logout"           401 (Http @("-X","POST","$base/api/auth/refresh","-b",$jar4))

""; if ($fail -eq 0) { "ALL AUTH CHECKS PASSED" } else { "$fail CHECK(S) FAILED" }