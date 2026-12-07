#Requires -Version 7
$ErrorActionPreference = "Stop"
$base = "http://localhost:8080"; $pw = "Passw0rd!x"
$script:fail = 0
$tmp = New-TemporaryFile; Set-Content $tmp "hello drivex"

function Api($method, $path, $token, $body) {
  Start-Sleep -Milliseconds 1300
  $h = @{}; if ($token) { $h.Authorization = "Bearer $token" }
  $p = @{ Uri="$base$path"; Method=$method; Headers=$h; SkipHttpErrorCheck=$true; StatusCodeVariable="sc" }
  if ($body) { $p.Body = ($body | ConvertTo-Json); $p.ContentType = "application/json" }
  $r = Invoke-RestMethod @p
  [pscustomobject]@{ Status=$sc; Body=$r }
}
function Up($token, $folder) {
  Start-Sleep -Milliseconds 1300
  $form = @{ file = Get-Item $tmp }; if ($folder) { $form.folder_id = $folder }
  $r = Invoke-RestMethod "$base/api/files" -Method Post -Headers @{Authorization="Bearer $token"} -Form $form -SkipHttpErrorCheck -StatusCodeVariable sc
  [pscustomobject]@{ Status=$sc; Body=$r }
}
function Check($name, $want, $got) {
  if ($got -eq $want) { "PASS  $name ($got)" } else { "FAIL  $name (want $want, got $got)"; $script:fail++ }
}

$ea = "a$(Get-Random)@t.com"; $eb = "b$(Get-Random)@t.com"
Check "register A" 201 (Api POST /api/users/register $null @{email=$ea;password=$pw}).Status
Check "register B" 201 (Api POST /api/users/register $null @{email=$eb;password=$pw}).Status
$ta = (Api POST /api/users/login $null @{email=$ea;password=$pw}).Body.token
$tb = (Api POST /api/users/login $null @{email=$eb;password=$pw}).Body.token
if (-not $ta -or -not $tb) {
  "SETUP FAILED: no tokens. Run: docker compose logs backend --tail 20"
  exit 1
}

$fileId   = (Up $ta $null).Body.id
$folderId = (Api POST /api/folders $ta @{name="private"}).Body.id
$innerId  = (Up $ta $folderId).Body.id
if (-not $fileId -or -not $folderId -or -not $innerId) {
  "SETUP FAILED: A could not create file/folder. Run: docker compose logs backend --tail 20"
  exit 1
}

""; "--- owner ---"
Check "A reads own file"        200 (Api GET "/api/files/$fileId" $ta).Status
Check "A reads own folder"      200 (Api GET "/api/folders/$folderId" $ta).Status
Check "A makes own subfolder"   201 (Api POST /api/folders $ta @{name="sub"; parent_id=$folderId}).Status

""; "--- B attacks A's data ---"
Check "B reads file"            404 (Api GET "/api/files/$fileId" $tb).Status
Check "B downloads file"        404 (Api GET "/api/files/$fileId/download" $tb).Status
Check "B deletes file"          404 (Api DELETE "/api/files/$fileId" $tb).Status
Check "B reads folder"          404 (Api GET "/api/folders/$folderId" $tb).Status
Check "B deletes folder"        404 (Api DELETE "/api/folders/$folderId" $tb).Status
Check "B plants subfolder"      404 (Api POST /api/folders $tb @{name="x"; parent_id=$folderId}).Status
Check "B uploads into folder"   404 (Up $tb $folderId).Status
$list = Api GET "/api/files?folder_id=$folderId" $tb
Check "B listing leaks nothing" "clean" $(if (($list.Body | ConvertTo-Json -Depth 5) -match $innerId) { "LEAK" } else { "clean" })

""; "--- other ---"
Check "no token"                401 (Api GET "/api/files/$fileId" $null).Status
Check "garbage id"              404 (Api GET "/api/files/not-a-uuid" $ta).Status
Check "A file survived"         200 (Api GET "/api/files/$fileId" $ta).Status
Check "A folder survived"       200 (Api GET "/api/folders/$folderId" $ta).Status

""; "--- new-code canaries ---"
Check "unknown-email login"     401 (Api POST /api/users/login $null @{email="nobody$(Get-Random)@t.com";password=$pw}).Status
Check "wrong-password login"    401 (Api POST /api/users/login $null @{email=$ea;password="wrongPass1!"}).Status
Check "duplicate register"      409 (Api POST /api/users/register $null @{email=$ea;password=$pw}).Status

Remove-Item $tmp -ErrorAction SilentlyContinue
""; if ($script:fail -eq 0) { "ALL CHECKS PASSED" } else { "$script:fail CHECK(S) FAILED" ; exit 1 }