"""Regera figuras a partir de exports query_range reais (Python + matplotlib).
Nenhum ponto é interpolado em dados ausentes; degraus apenas visualizam gauges/contadores.
"""
from pathlib import Path
import json
import math
import matplotlib.pyplot as plt

ROOT = Path(__file__).resolve().parent
COLORS = {"partner-slow": "#2868A5", "partner-flaky": "#A84324",
          "partner-degrading": "#21835B"}

def read(name):
    doc = json.loads((ROOT / (name + ".json")).read_text())
    return doc["start_unix"], doc["end_unix"], doc["response"]["data"]["result"]

def xy(series, start, factor=1):
    return [t-start for t, v in series["values"]], [
        float(v)*factor if math.isfinite(float(v)) else math.nan
        for t, v in series["values"]]

def setup(ax, title, ylabel, start, end):
    ax.set(title=title, xlabel="Segundos desde início da sessão", ylabel=ylabel,
           xlim=(0, end-start))
    ax.grid(alpha=.25)

def save(fig, filename):
    fig.tight_layout()
    fig.savefig(ROOT / filename, dpi=170, bbox_inches="tight")
    plt.close(fig)

for name, title in [("before-p95", "Antes — p95 POST /quotes"),
                    ("after-p95", "Depois — p95 POST /quotes")]:
    start, end, series = read(name)
    fig, ax = plt.subplots(figsize=(8, 4.2))
    setup(ax, title + " | PromQL rate[5m]", "p95 estimado (s)", start, end)
    ax.set_ylim(0, 10.5)
    for s in series:
        x, y = xy(s, start)
        ax.plot(x,y,"o-",color="#2868A5",lw=2)
        for i,v in enumerate(y):
            if i==len(y)-1 and math.isfinite(v):
                ax.annotate(f"{v:.3f} s",(x[i],v),xytext=(-5,10),
                            textcoords="offset points",ha="right",fontweight="bold")
    save(fig, name+".png")

start,end,series=read("after-hit-rate")
fig,ax=plt.subplots(figsize=(8,4.2))
setup(ax,"Cache — acertos acumulados na sessão padrão","Hit rate (%)",start,end)
ax.set_ylim(0,100)
for s in series:
    x,y=xy(s,start,100)
    ax.plot(x,y,"o-",color="#21835B",lw=2)
    for i,v in enumerate(y):
        if i==0 or i==len(y)-1:
            ax.annotate(f"{v:.2f}%",(x[i],v),xytext=(-7,5),textcoords="offset points",ha="right")
save(fig,"after-hit-rate.png")

start,end,series=read("after-breaker-state")
fig,ax=plt.subplots(figsize=(9,4.3))
setup(ax,"Estado observado por parceiro — carga padrão + sondas","Estado",start,end)
ax.set(ylim=(-.15,2.2),yticks=[0,1,2],yticklabels=["0 closed","1 open","2 half_open"])
for s in series:
    name=s["metric"]["partner"]
    x,y=xy(s,start)
    ax.step(x,y,where="post",label=name,color=COLORS[name],lw=2,alpha=.8)
    ax.plot(x,y,".",color=COLORS[name])
ax.legend(loc="upper right")
save(fig,"after-breaker-state.png")

start,end,series=read("after-breaker-transitions")
fig,axes=plt.subplots(2,1,figsize=(9,6.4),sharex=True)
edges=[("closed","open"),("open","half_open"),("half_open","open"),("half_open","closed")]
edge_colors=["#A84324","#C68712","#8C4BA8","#21835B"]
for ax,name in zip(axes,["partner-flaky","partner-degrading"]):
    setup(ax,name+" — transições detectadas (valor acumulado)","Aresta",start,end)
    ax.set(ylim=(-.5,3.5),yticks=range(4),yticklabels=[" → ".join(e) for e in edges])
    ax.invert_yaxis()
    for s in series:
        m=s["metric"]
        if m["partner"]!=name:continue
        edge=m["from"],m["to"]
        row=edges.index(edge)
        x,y=xy(s,start)
        last=0
        for t,v in zip(x,y):
            if math.isfinite(v) and v!=last:
                ax.scatter(t,row,color=edge_colors[row],s=90,zorder=3)
                ax.annotate(f"{int(v)}",(t,row),xytext=(7,-4),textcoords="offset points",
                            color=edge_colors[row],fontweight="bold")
                last=v
save(fig,"after-breaker-transitions.png")

start,end,series=read("after-partner-latency")
fig,ax=plt.subplots(figsize=(8,4.2))
setup(ax,"Chamadas externas efetivas — p95 por parceiro, rate[5m]","p95 estimado (s)",start,end)
for s in series:
    name=s["metric"]["partner"]
    x,y=xy(s,start)
    ax.plot(x,y,".-",label=name,color=COLORS[name],lw=2)
ax.legend(loc="best")
save(fig,"after-partner-latency.png")
