python3 - <<'EOF'
from pathlib import Path

p = Path("index.html")
html = p.read_text(encoding="utf-8")

old_session = '''                    <figure class="session reveal-up delay-1">
                        <figcaption>Cross-device relay · Example dispatch</figcaption>
                        <div class="log">
                            <div><b class="user">You</b> &nbsp; /team switch MobileOps</div>
                            <div><b class="user">You</b> &nbsp; /team peers</div>
                            <div><b>Relay</b> &nbsp; DesktopBuild (online) · CoreAPI (online)</div>
                            <div><b class="user">You</b> &nbsp; /send_team DesktopBuild Run the integration suite against &amp;retry.go</div>
                            <div><b class="peer">DesktopBuild</b> &nbsp; Verified on workstation: 14/14 tests pass after fixing the zero-timeout retry guard.</div>
                        </div>
                    </figure>\n'''

assert old_session in html, "Could not find .session placeholder block"
html = html.replace(old_session, '', 1)

# Center the text-only #teams header cleanly in 100svh
html = html.replace(
    '                <article class="slide" id="teams">\n                    <div class="slide-header reveal-up">',
    '                <article class="slide" id="teams">\n                    <div class="slide-header reveal-up" style="margin-bottom: 0;">',
    1
)

p.write_text(html, encoding="utf-8")
print("Removed teams placeholder block.")
EOF
git diff --stat index.html