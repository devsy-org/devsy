import http.server, os, shutil, socket, ssl, subprocess, sys, tempfile, threading, platform

WIN = os.name == "nt"
MAC = sys.platform == "darwin"
NAMES = ["api-fix.localhost", "web.api-fix.localhost"]
work = tempfile.mkdtemp()
os.chdir(work)


def run(label, cmd, timeout=40):
    try:
        p = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
        out = (p.stdout + p.stderr).strip().replace("\n", " | ")[:220]
        print(f"RESULT {label}: exit={p.returncode} {out}", flush=True)
        return p.returncode
    except subprocess.TimeoutExpired:
        print(f"RESULT {label}: TIMEOUT (waiting for input or hung)", flush=True)
    except FileNotFoundError:
        print(f"RESULT {label}: not installed", flush=True)


print("PLATFORM", platform.platform())
for n in NAMES:
    try:
        print(f"RESULT resolve python {n}:", sorted({a[4][0] for a in socket.getaddrinfo(n, 80)}))
    except Exception as e:
        print(f"RESULT resolve python {n}: {e}")
    run(f"resolve node {n}", ["node", "-e", f"require('dns').lookup('{n}',{{all:true}},(e,a)=>console.log(e?e.code:a.map(x=>x.address).join()))"])

open("m.go", "w").write('''package main
import ("context";"fmt";"net";"os")
func main(){for _,p:=range []bool{false,true}{r:=&net.Resolver{PreferGo:p};a,e:=r.LookupHost(context.Background(),os.Args[1]);fmt.Println("preferGo",p,a,e)}}
''')
for n in NAMES:
    run(f"resolve go {n}", ["go", "run", "m.go", n], 120)

for host, port in [("127.0.0.1", 80), ("127.0.0.1", 443), ("0.0.0.0", 443), ("::1", 443), ("::", 443), ("127.0.0.2", 443)]:
    s = socket.socket(socket.AF_INET6 if ":" in host else socket.AF_INET)
    try:
        s.bind((host, port))
        s.listen()
        print(f"RESULT bind unprivileged {host}:{port}: ok")
    except Exception as e:
        print(f"RESULT bind unprivileged {host}:{port}: {e}")
    finally:
        s.close()
if not WIN:
    print("RESULT uid", os.getuid())

openssl = shutil.which("openssl") or r"C:\Program Files\Git\usr\bin\openssl.exe"
open("ca.cnf", "w").write("[req]\ndistinguished_name=d\nx509_extensions=v3\n[d]\n[v3]\nbasicConstraints=critical,CA:TRUE\nkeyUsage=critical,keyCertSign,cRLSign\nnameConstraints=critical,permitted;DNS:localhost\n")
open("leaf.cnf", "w").write("subjectAltName=DNS:api-fix.localhost,DNS:localhost\nextendedKeyUsage=serverAuth\nkeyUsage=critical,digitalSignature\n")
run("openssl ca", [openssl, "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes", "-keyout", "ca.key", "-out", "ca.pem", "-days", "2", "-subj", "/CN=Devsy probe CA", "-config", "ca.cnf"])
run("openssl csr", [openssl, "req", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes", "-keyout", "leaf.key", "-out", "leaf.csr", "-subj", "/CN=api-fix.localhost"])
run("openssl leaf", [openssl, "x509", "-req", "-in", "leaf.csr", "-CA", "ca.pem", "-CAkey", "ca.key", "-CAcreateserial", "-out", "leaf.pem", "-days", "2", "-extfile", "leaf.cnf"])


class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b"probe-ok")

    def log_message(self, *a):
        pass


def serve(port, tls):
    srv = http.server.ThreadingHTTPServer(("127.0.0.1", port), H)
    if tls:
        ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        ctx.load_cert_chain("leaf.pem", "leaf.key")
        srv.socket = ctx.wrap_socket(srv.socket, server_side=True)
    threading.Thread(target=srv.serve_forever, daemon=True).start()


serve(8123, False)
serve(8443, True)
curl = "curl.exe" if WIN else "curl"
for n in NAMES:
    run(f"curl http {n}", [curl, "-sS", "--noproxy", "*", "--max-time", "10", f"http://{n}:8123/"])

npm = shutil.which("npm")
npx = shutil.which("npx")
run("playwright install", [npm, "install", "--no-save", "--prefix", work, "playwright@1"], 300)
cli = os.path.join(work, "node_modules", "playwright", "cli.js")
run("playwright browsers", ["node", cli, "install", "--with-deps", "chromium", "firefox", "webkit"], 900)
open("b.js", "w").write('''const pw=require('playwright');(async()=>{for(const b of ['chromium','firefox','webkit']){let br;try{br=await pw[b].launch();for(const u of ['http://api-fix.localhost:8123/','http://web.api-fix.localhost:8123/','https://api-fix.localhost:8443/']){try{const p=await br.newPage();await p.goto(u,{timeout:15000});console.log('RESULT browser',process.argv[2],b,u,(await p.textContent('body')).trim());await p.close()}catch(e){console.log('RESULT browser',process.argv[2],b,u,e.message.split('\\n')[0])}}}catch(e){console.log('RESULT browser',b,e.message.split('\\n')[0])}finally{if(br)await br.close()}}})()''')


def browsers(stage):
    p = subprocess.run(["node", "b.js", stage], capture_output=True, text=True, timeout=200)
    print(p.stdout, p.stderr[-800:], flush=True)


def clients(stage):
    url = "https://api-fix.localhost:8443/"
    ip = "https://localhost:8443/"
    run(f"{stage} curl", [curl, "-sS", "--noproxy", "*", "--max-time", "10", url])
    run(f"{stage} node", ["node", "-e", f"fetch('{ip}').then(r=>r.text()).then(console.log).catch(e=>console.log(e.cause?e.cause.code:e.message))"])
    run(f"{stage} node --use-system-ca", ["node", "--use-system-ca", "-e", f"fetch('{ip}').then(r=>r.text()).then(console.log).catch(e=>console.log(e.cause?e.cause.code:e.message))"])
    run(f"{stage} python", [sys.executable, "-c", f"import urllib.request as u;print(u.urlopen('{ip}',timeout=10).read())"])
    open("g.go", "w").write('package main\nimport ("fmt";"io";"net/http")\nfunc main(){r,e:=http.Get("' + ip + '");if e!=nil{fmt.Println(e);return};b,_:=io.ReadAll(r.Body);fmt.Println(string(b))}\n')
    run(f"{stage} go", ["go", "run", "g.go"], 120)
    run(f"{stage} git", ["git", "ls-remote", ip + "x.git"])


print("== before trust")
clients("untrusted")
browsers("untrusted")

print("== user-level trust, no admin")
if MAC:
    kc = os.path.expanduser("~/Library/Keychains/login.keychain-db")
    run("trust user keychain", ["security", "add-trusted-cert", "-r", "trustRoot", "-p", "ssl", "-k", kc, "ca.pem"], 25)
elif WIN:
    run("trust user store", ["certutil", "-user", "-f", "-addstore", "Root", "ca.pem"], 25)
clients("after-user-trust")

print("== admin trust")
if MAC:
    run("trust system keychain", ["sudo", "security", "add-trusted-cert", "-d", "-r", "trustRoot", "-p", "ssl", "-k", "/Library/Keychains/System.keychain", "ca.pem"], 40)
elif WIN:
    run("trust machine store", ["certutil", "-f", "-addstore", "Root", "ca.pem"], 40)
else:
    run("copy ca", ["sudo", "cp", "ca.pem", "/usr/local/share/ca-certificates/devsy-probe.crt"])
    run("update-ca", ["sudo", "update-ca-certificates"])
clients("admin")
browsers("admin")
