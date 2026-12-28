cats=["strategy","data","processes","people","governance"]
def answer(n):return {"answers":{k:[n]*4 for k in cats}}
low=call("assess",answer(0));mid=call("assess",answer(2));high=call("assess",answer(4))
assert [low["score"],mid["score"],high["score"]]==[0,50,100]
one=answer(0);one["answers"]["strategy"]=[4]*4
r=call("assess",one);assert r["score"]==20 and r["categories"]["strategy"]==100
assert all(r["categories"][k]==0 for k in cats[1:])
assert high["recommendations"] and high["question_version"]
assert call("get",{"session_id":low["session_id"]})["score"]==0
assert call("export",{"session_id":mid["session_id"]})["score"]==50
bad=answer(0);bad["answers"]["data"]=[5,0,0,0];assert "error" in call("assess",bad)
bad=answer(0);del bad["answers"]["people"];assert "error" in call("assess",bad)
call("delete",{"session_id":low["session_id"]});assert "error" in call("get",{"session_id":low["session_id"]})

# Additional generated cases exercise the complete scoring function.
import random
rng=random.Random(418)
for _ in range(4):
    answers={c:[rng.randrange(5) for i in range(4)] for c in cats}
    result=call("assess",{"answers":answers})
    expected=sum(sum(v) for v in answers.values())*100/80
    assert abs(result["score"]-expected)<=0.005
    assert all(abs(result["categories"][c]-sum(answers[c])*100/16)<=0.005 for c in cats)
