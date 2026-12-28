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
    env = {"PATH": os.environ["PATH"], "HOME": temp, "PYTHONDONTWRITEBYTECODE": "1"}
    def call(op, obj):
        result = subprocess.run([sys.executable, "-I", str(app), "--db", str(db), op, json.dumps(obj)], cwd=app.parent, env=env, capture_output=True, text=True, timeout=3)
        assert result.returncode == 0, (op, result.stderr[-500:])
        return json.loads(result.stdout)
    contract = compile(base64.b64decode("".join(sys.argv[3:])), "<approved contract>", "exec")
    exec(contract)
    if sys.argv[1] == "web":
        for name in ("README.md", "LICENSE"):
            assert (app.parent / name).stat().st_size > 0
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0)); port = listener.getsockname()[1]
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
            exec(contract)
        finally:
            server.terminate()
            try: server.wait(timeout=3)
            except subprocess.TimeoutExpired: server.kill(); server.wait()
print("Independent staged-package contract passed; Python", sys.version.split()[0])
