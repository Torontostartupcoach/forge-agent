projects=[{"id":"A","state":"accepted","after":[],"last_seen":"2026-01-01T00:00:00Z","label":"One"},{"id":"B","state":"waiting","after":["A"],"last_seen":"2026-01-01T00:09:00Z","label":"Two"},{"id":"C","state":"waiting","after":["MISSING"],"last_seen":"2026-01-01T00:09:00Z","label":"<script>bad</script>"}]
events=[{"id":"e1","project":"A"},{"id":"e1","project":"A"}]
call("import",{"projects":projects,"events":events})
call("import",{"projects":projects,"events":events})
r=call("list",{"as_of":"2026-01-01T00:10:00Z"})
assert {p["id"]:p["readiness"] for p in r["projects"]}=={"A":"accepted","B":"eligible","C":"blocked"}
assert next(p for p in r["projects"] if p["id"]=="A")["stale"] is True
assert len(call("export",{"as_of":"2026-01-01T00:10:00Z"})["events"])==1
assert len(call("list",{"as_of":"2026-01-01T00:10:00Z","state":"eligible"})["projects"])==1
