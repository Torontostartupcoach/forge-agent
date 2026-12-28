import ast, base64, json, os, pathlib, socket, subprocess, sys, tarfile, tempfile, time, urllib.request, urllib.error, io
# The approved command embeds this harness and contract outside editable files.
with tempfile.TemporaryDirectory() as temp:
    root = pathlib.Path(temp)
    # Package the exact staged Git tree, and exercise a fresh installation.
    tree = subprocess.check_output(["git", "write-tree"], text=True).strip()
    archive = subprocess.check_output(["git", "archive", "--format=tar", tree])
    with tarfile.open(fileobj=io.BytesIO(archive)) as tar:
        tar.extractall(root / "install", filter="data")
    app = root / "install" / "app.py"
    db = root / "state.sqlite"
    assert app.is_file()
    # The starter profile has no third-party Python requirements. Check static
    # imports against this runtime's standard library and local source modules.
    local_modules = {p.stem for p in app.parent.glob("*.py")} | {p.name for p in app.parent.iterdir() if p.is_dir()}
    allowed = sys.stdlib_module_names | local_modules
    for path in app.parent.rglob("*.py"):
        for node in ast.walk(ast.parse(path.read_text(encoding="utf-8"))):
            if isinstance(node, ast.Import):
                assert all(alias.name.split(".")[0] in allowed for alias in node.names), "third-party import requires approved profile"
            if isinstance(node, ast.ImportFrom) and node.level == 0:
                assert node.module.split(".")[0] in allowed, "third-party import requires approved profile"
    for pattern in ("requirements*.txt", "Pipfile*", "poetry.lock", "uv.lock", "package.json"):
        assert not list(app.parent.glob(pattern)), "dependency manifest must use an approved profile"
    env = {"PATH": os.environ["PATH"], "HOME": temp, "TMPDIR": temp, "PYTHONDONTWRITEBYTECODE": "1"}
    def call(op, obj):
        result = subprocess.run([sys.executable, "-I", str(app), "--db", str(db), op, json.dumps(obj)], cwd=app.parent, env=env, capture_output=True, text=True, timeout=3)
        assert result.returncode == 0, (op, result.stderr[-500:])
        return json.loads(result.stdout)
    contract = compile(base64.b64decode("".join(sys.argv[3:])), "<approved contract>", "exec")
    if sys.argv[1] != "browser":
        exec(contract)
    if sys.argv[1] in ("web", "browser"):
        for name in ("README.md", "LICENSE"):
            assert (app.parent / name).stat().st_size > 0
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0)); port = listener.getsockname()[1]
        env["FORGE_APP_HOST"] = "0.0.0.0"
        server = subprocess.Popen([sys.executable, "-I", str(app), "--db", str(root / "web-state.sqlite"), "serve", str(port)], cwd=app.parent, env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            for _ in range(20):
                try:
                    with urllib.request.urlopen(f"http://127.0.0.1:{port}/", timeout=.5) as response:
                        page = response.read().decode()
                    break
                except OSError:
                    time.sleep(.1)
            else:
                raise AssertionError("fresh install HTTP server unavailable")
            assert "<html" in page.lower() and "<form" in page.lower(), "expected interactive HTML"
            # Execute the same full independent workflow contract through HTTP
            # against a separate database, so no CLI-created state is reused.
            def call(op, obj):
                req = urllib.request.Request(f"http://127.0.0.1:{port}/api/{op}", data=json.dumps(obj).encode(), headers={"Content-Type":"application/json"})
                try:
                    response = urllib.request.urlopen(req, timeout=2)
                except urllib.error.HTTPError as error:
                    response = error
                with response:
                    assert response.headers.get_content_type() == "application/json"
                    return json.loads(response.read())
            if sys.argv[1] == "web":
                exec(contract)
            else:
                # Real browser form interactions, against a fresh independent DB.
                with socket.socket() as listener:
                    listener.bind(("127.0.0.1", 0)); driver_port = listener.getsockname()[1]
                driver = subprocess.Popen(["chromedriver", "--port=" + str(driver_port), "--allowed-ips=127.0.0.1"], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
                sid = None
                def wd(method, path, data=None):
                    req = urllib.request.Request(f"http://127.0.0.1:{driver_port}" + path, data=None if data is None else json.dumps(data).encode(), headers={"Content-Type":"application/json"}, method=method)
                    with urllib.request.urlopen(req, timeout=5) as response:
                        return json.loads(response.read())["value"]
                try:
                    for _ in range(30):
                        try:
                            wd("GET", "/status")
                            break
                        except OSError:
                            time.sleep(.1)
                    session = wd("POST", "/session", {"capabilities":{"alwaysMatch":{"browserName":"chrome","goog:chromeOptions":{"binary":"/usr/bin/chromium","args":["--headless","--no-sandbox","--disable-dev-shm-usage","--disable-gpu","--no-first-run","--disable-background-networking","--window-size=1280,900","--user-data-dir="+str(root/"chrome")]}}}})
                    sid = "/session/" + session["sessionId"]
                    wd("POST", sid+"/url", {"url":f"http://127.0.0.1:{port}/"})
                    def element(selector):
                        return wd("POST", sid+"/element", {"using":"css selector","value":selector})["element-6066-11e4-a52e-4f735466cecf"]
                    submit = element("#forge-submit")
                    def call(op, obj):
                        # Set real form controls with input/change events, then
                        # use WebDriver's user-level click to submit the form.
                        wd("POST", sid+"/execute/sync", {"script":"const s=document.querySelector('#forge-operation'), t=document.querySelector('#forge-input'); if(![...s.options].some(o=>o.value===arguments[0])) throw Error('missing operation'); s.value=arguments[0]; s.dispatchEvent(new Event('change',{bubbles:true})); t.value=arguments[1]; t.dispatchEvent(new Event('input',{bubbles:true})); document.querySelector('#forge-result').textContent='';", "args":[op,json.dumps(obj)]})
                        wd("POST", sid+"/element/"+submit+"/click", {})
                        for _ in range(35):
                            raw = wd("POST", sid+"/execute/sync", {"script":"const r=document.querySelector('#forge-result'); return r.getClientRects().length ? r.innerText : '';", "args":[]})
                            if raw:
                                try: return json.loads(raw)
                                except ValueError: pass
                            time.sleep(.05)
                        raise AssertionError("browser form did not produce visible JSON for "+op)
                    exec(contract)
                    screenshot_path = os.environ.get("FORGE_BROWSER_SMOKE_SCREENSHOT")
                    if screenshot_path:
                        pathlib.Path(screenshot_path).write_bytes(base64.b64decode(wd("GET", sid+"/screenshot")))
                    print("Chromium browser workflow contract passed")
                finally:
                    if sid:
                        try: wd("DELETE", sid)
                        except OSError: pass
                    driver.terminate()
                    try: driver.wait(timeout=3)
                    except subprocess.TimeoutExpired: driver.kill(); driver.wait()
        finally:
            server.terminate()
            try: server.wait(timeout=3)
            except subprocess.TimeoutExpired: server.kill(); server.wait()
print("Independent staged-package contract passed; Python", sys.version.split()[0])
