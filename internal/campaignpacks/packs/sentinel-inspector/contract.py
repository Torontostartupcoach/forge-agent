import hashlib
item={"path":"proof.txt","content":"hello","sha256":hashlib.sha256(b"hello").hexdigest()}
packet={"schema":1,"state":"completed","tasks":2,"total":2,"artifacts":[item],"checks":[{"id":"build","required":True,"exit_code":0},{"id":"test","required":True,"exit_code":0}],"attempts":[{"task":"a","ordinal":1},{"task":"b","ordinal":1}]}
assert call("inspect",packet)["verdict"]=="accepted"
assert call("inspect",dict(packet,artifacts=[dict(item,content="bad")]))["verdict"]=="rejected"
assert call("inspect",dict(packet,artifacts=[]))["verdict"]=="incomplete"
assert call("inspect",dict(packet,tasks=1))["verdict"]=="incomplete"
assert call("inspect",dict(packet,checks=[{"id":"build","required":True,"exit_code":1}]))["verdict"]=="rejected"
assert call("inspect",dict(packet,attempts=[packet["attempts"][0]]*2))["verdict"]=="rejected"
assert call("inspect",dict(packet,artifacts=[dict(item,path="../secret")]))["verdict"]=="rejected"
assert call("inspect",dict(packet,schema=999))["verdict"]=="rejected"

alternate={"path":"evidence.json","content":"{\"ok\":true}","sha256":hashlib.sha256(b'{"ok":true}').hexdigest()}
assert call("inspect",dict(packet,artifacts=[alternate]))["verdict"]=="accepted"
assert call("inspect",dict(packet,artifacts=[alternate,alternate]))["verdict"]=="rejected"
