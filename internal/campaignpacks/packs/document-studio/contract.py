a={"id":"INV-001","vendor":"Example Fabrication","subtotal":"100.00","tax":"13.00","total":"113.00"}
assert call("intake",a)["status"]=="accepted"
assert call("intake",a)["status"]=="duplicate"
b=dict(a,id="INV-002",total="112.99")
assert call("intake",b)["status"]=="exception"
assert call("intake",dict(a,id=""))["status"]=="exception"
assert call("review",{"id":"INV-002","decision":"approve"})["status"]=="exception"
assert call("export",{})["drafts"]==[]
assert call("review",{"id":"INV-001","decision":"approve"})["status"]=="approved"
assert call("review",{"id":"INV-001","decision":"approve"})["status"]=="approved"
assert len(call("export",{})["drafts"])==1
assert call("export",{})["drafts"][0]["id"]=="INV-001"
assert len(call("list",{})["items"])==2
assert len(call("list",{})["audit"])>=3
