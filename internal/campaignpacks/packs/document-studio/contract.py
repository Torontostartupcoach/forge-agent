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

# Verify a different amount and vendor, and rejection/duplicate behavior.
third={"id":"INV-003","vendor":"Harbour Supplies","subtotal":"47.25","tax":"6.14","total":"53.39"}
assert call("intake",third)["status"]=="accepted"
assert call("review",{"id":"INV-003","decision":"reject"})["status"]=="rejected"
assert len(call("export",{})["drafts"])==1
