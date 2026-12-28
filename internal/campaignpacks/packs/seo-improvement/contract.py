prior={"property":"example.test","start":"2026-01-01","end":"2026-01-07","queries":[{"query":"automation","clicks":120,"impressions":1000,"position":10},{"query":"zero","clicks":0,"impressions":10,"position":20},{"query":"lost","clicks":1,"impressions":10,"position":5}],"audit_score":80}
current={"property":"example.test","start":"2026-01-08","end":"2026-01-14","queries":[{"query":"automation","clicks":150,"impressions":1100,"position":7},{"query":"zero","clicks":2,"impressions":12,"position":18},{"query":"new","clicks":1,"impressions":10,"position":8}],"audit_score":85}
r=call("compare",{"prior":prior,"current":current}); rows={x["query"]:x for x in r["rows"]}
assert rows["automation"]["click_delta"]==30 and rows["automation"]["click_percent"]==25 and rows["automation"]["position_improvement"]==3
assert rows["zero"]["click_percent"] is None
assert rows["lost"]["status"]=="missing" and rows["new"]["status"]=="new"
assert r["audit_delta"]==5
assert r==call("compare",{"prior":prior,"current":current})
assert "error" in call("compare",{"prior":prior,"current":dict(current,property="other.test")})
assert "error" in call("compare",{"prior":prior,"current":dict(current,start="2026-01-07")})

worse=dict(current,queries=[dict(current["queries"][0],clicks=60,position=12)])
r=call("compare",{"prior":prior,"current":worse}); a=next(row for row in r["rows"] if row["query"]=="automation")
assert a["click_delta"]==-60 and a["click_percent"]==-50 and a["position_improvement"]==-2
