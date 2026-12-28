items=[{"host":"A","type":"app","name":"Alpha","installed":"1.9.0","available":"1.10.0"},{"host":"B","type":"app","name":"Alpha","installed":"1.3.0","available":"1.3.0"},{"host":"A","type":"cli","name":"Beta","installed":"","available":"2.0.0"},{"host":"A","type":"container","name":"Gamma","installed":"1.0.0","available":"2.0.0","stale":True}]
call("import",{"items":items}); call("import",{"items":items})
rows=call("list",{})["items"]
assert len(rows)==4
assert {r["name"]+r["host"]:r["status"] for r in rows}=={"AlphaA":"update","AlphaB":"current","BetaA":"unknown","GammaA":"stale"}
call("note",{"host":"A","type":"app","name":"Alpha","note":"review Friday"})
call("import",{"items":items})
assert call("list",{"host":"A","status":"update"})["items"][0]["note"]=="review Friday"
assert call("export",{})["items"]==call("list",{})["items"]

call("import",{"items":[{"host":"C","type":"app","name":"Delta","installed":"2.0.0","available":"1.9.9"}]})
assert call("list",{"host":"C"})["items"][0]["status"]=="current"
