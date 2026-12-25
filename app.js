import {openLabel,openProject,viewing} from './project.js'
import './style.css'
import data from './data.json'
import {createIcons,Blocks,GitBranch,ChevronsUpDown,PanelLeft,Search,Workflow,CodeXml,GitCompareArrows,ShoppingBag,Wallet,Boxes,ChevronDown,ChevronRight,Play,Square,ShieldCheck,Calculator,Ticket,PackageCheck,Database,Radio,Check,OctagonX,ArrowRight,ArrowDown,Plus,Minus,Scan,LocateFixed,Copy,X,FileCode2,CornerDownRight,Waypoints,Maximize2,Minimize2,CheckCircle2,Undo2} from 'lucide'
const icons={Blocks,GitBranch,ChevronsUpDown,PanelLeft,Search,Workflow,CodeXml,GitCompareArrows,ShoppingBag,Wallet,Boxes,ChevronDown,ChevronRight,Play,Square,ShieldCheck,Calculator,Ticket,PackageCheck,Database,Radio,Check,OctagonX,ArrowRight,ArrowDown,Plus,Minus,Scan,LocateFixed,Copy,X,FileCode2,CornerDownRight,Waypoints,Maximize2,Minimize2,CheckCircle2,Undo2}
const $=s=>document.querySelector(s), icon=n=>`<i data-lucide="${n}"></i>`, refresh=()=>createIcons({icons})
const btn=(a,t,c='',hint='')=>`<button data-a="${a}" class="${c}" title="${hint}">${t}</button>`
const flows=[
 ['订单中心','创建订单','CreateOrder','/api/orders','ShoppingBag'],
 ['订单中心','取消订单','CancelOrder','/api/orders/cancel','ShoppingBag'],
 ['支付中心','订单支付','PayOrder','/api/payments','Wallet'],
 ['库存中心','扣减库存','DeductStock','/api/stock/deduct','Boxes']]
const info={
 ValidateUser:['校验用户身份','ShieldCheck','验证当前用户是否有效。校验失败时直接返回错误，订单创建流程结束。'],
 CalculateTotal:['计算订单金额','Calculator','计算优惠前的订单总金额，供后续优惠和下单使用。'],
 HasCoupon:['是否使用优惠券','Ticket','判断当前订单是否使用优惠券。若使用，先计算优惠金额，再锁定库存。否则直接锁定库存。'],
 ApplyCoupon:['应用优惠券','Ticket','根据优惠券规则调整订单应付金额，然后继续锁定库存。'],
 LockStock:['锁定库存','PackageCheck','尝试锁定订单所需的商品库存。锁定失败时返回库存不足。'],
 SaveOrder:['保存订单','Database','保存当前订单，随后发布订单事件。'],
 PublishEvent:['发布业务事件','Radio','通知下游处理本次业务变更。'],
 LoadOrder:['读取订单','Database'],IsPaid:['订单是否已支付','Wallet'],Refund:['发起退款','Undo2'],ReleaseStock:['释放库存','Boxes'],Cancel:['取消订单','ShoppingBag'],Authorize:['校验支付授权','ShieldCheck'],Charge:['发起扣款','Wallet'],Confirm:['确认支付','CheckCircle2'],HasStock:['检查可用库存','Boxes'],Deduct:['扣减库存','Boxes']}
let index=0,mode=0,version=0,selected='HasCoupon',nodes,edges,steps,snap,zoom=1,x=0,y=0,trace=null,timer,fold=new Set(),hidden=false
const view=$('#view'),dialog=$('dialog')
function build(){
 snap=data[version];steps=snap.Flows[flows[index][2]]
 const old=data[1].Flows[flows[index][2]].flatMap(n=>[n,...n.Branch||[]])
 nodes=[];edges=[]
 function add(n,r,c){
 let [title,ico,desc]=info[n.Name]||[n.Name,c?'OctagonX':'CheckCircle2',`返回「${n.Name}」，结束本次流程。`]
 let kind=n.Branch?'判断条件':!info[n.Name]?c?'异常返回':'成功返回':ico==='Database'?'数据操作':ico==='Radio'?'消息事件':'业务处理'
 let color=!info[n.Name]?c?'red':'green':ico==='Database'?'purple':n.Branch?'orange':'blue'
 nodes.push({...n,title,ico,kind,desc:desc||`在「${flows[index][1]}」中调用 ${n.Name} 执行「${title}」。`,color,x:c*272,y:r*111,added:mode===2&&!old.some(o=>o.Name===n.Name)})
 }
 steps.forEach((n,i)=>{
 add(n,i,0)
 const next=steps[i+1],b=n.Branch?.[0]
 if(next)edges.push([n.Name,next.Name,b?n.Neg?'是':'否':''])
 if(b){
 const stop=!info[b.Name]
 add(b,i,stop?1:-1)
 edges.push([n.Name,b.Name,n.Neg?'否':'是'])
 if(!stop)edges.push([b.Name,next.Name,''])
 }
 })
 if(!nodes.some(n=>n.Name===selected))selected=steps[0].Name
}
const find=id=>nodes.find(n=>n.Name===id)
function render(reset=false){
 build()
 let [group,name,fn,path]=flows[index]
 $('header').innerHTML=`<strong><span class="logo">${icon('blocks')}</span>LogicMap</strong>${btn('side',icon('panel-left'),'','切换目录')}<b class="sep"></b><span class="crumb">${group} ${icon('chevron-right')} <b>${name}</b></span><nav>${['业务流程','源码','版本对比'].map((t,i)=>btn('mode'+i,icon(['workflow','code-xml','git-compare-arrows'][i])+t,mode===i?'active':'')).join('')}</nav>${btn('search',icon('search')+'搜索 <kbd>⌘ K</kbd>','search')}<span class="avatar">YU</span>`
 $('aside').innerHTML=`<div class="repo"><span>Go</span><div><b>commerce-api</b><small>${icon('git-branch')} ${version?'base':'main'}</small></div></div><div class="projectOpen"><button class="primary" data-a="open">${openLabel}</button></div><div class="cap">业务目录</div>`+
 [...new Set(flows.map(f=>f[0]))].map((g,j)=>btn('group'+j,icon(fold.has(j)?'chevron-right':'chevron-down')+icon(flows.find(f=>f[0]===g)[4])+g,'group')+(fold.has(j)?'':flows.map(([a,b],i)=>a===g?btn('flow'+i,'<em>POST</em>'+b,'item '+(i===index?'chosen':'')):'').join(''))).join('')+
 `<footer><span></span>本地示例 · 4 个接口</footer>`
 $('section').innerHTML=`<div><h2>${name}</h2><div class="route"><em>POST</em>${path}</div></div>`+(mode===2?`<div class="switch">${btn('base','base',version?'chosen':'')}${icon('arrow-right')}${btn('main','main',version?'':'chosen')}<b class="green">${index?'无变更':'+2 节点'}</b></div>`:mode===0?btn(trace?'stop':'run',icon(trace?'square':'play')+(trace?'退出模拟':'模拟执行'),'primary'):'')
 if(mode===1){
 view.innerHTML=`<div class="file">${icon('file-code-2')} sample/order.go</div><div class="source">${code(1,snap.Source.length,true)}</div>`
 $('.source .hl')?.scrollIntoView({block:'center'})
 }else{
 view.innerHTML='<div id="world"></div><div class="controls">'+btn('minus',icon('minus'),'','缩小')+btn('reset','','percent','恢复 100%')+btn('plus',icon('plus'),'','放大')+btn('fit',icon('scan'),'','适应画布')+btn('focus',icon('locate-fixed'),'','定位选中节点')+'</div>'+btn('full',icon(document.body.classList.contains('full')?'minimize-2':'maximize-2'),'fullbtn','切换专注模式')+'<div id="sim"></div>'
 if(reset)home()
 draw()
 }
 detail();refresh()
}
function home(){
 zoom=Math.min(1,(view.clientWidth-32)/(index===0&&!version?750:580))
 x=view.clientWidth/2;y=68
 x-=(Math.max(...nodes.map(n=>n.x))+Math.min(...nodes.map(n=>n.x)))*zoom/2
}
function transform(){
 $('#world').style.transform=`translate(${x}px,${y}px) scale(${zoom})`
 $('.percent').textContent=Math.round(zoom*100)+'%'
 view.style.backgroundPosition=x+'px '+y+'px'
}
function draw(){
 let labels=''
 const lines=edges.map(([from,to,label])=>{
 let a=find(from),b=find(to),side=a.y===b.y,d=Math.sign(b.x-a.x)
 let path=side?`M${a.x+d*101} ${a.y} H${b.x-d*105}`:a.x===b.x?`M0 ${a.y+32} V${b.y-37}`:`M${a.x} ${a.y+32} V${b.y-15} q0 15 15 15 H-105`
 let active=trace?.some((id,i)=>id===from&&trace[i+1]===to)
 if(label)labels+=`<span class="label ${label==='是'?'green':'gray'}" style="left:${side?(a.x+b.x)/2:0}px;top:${side?a.y:a.y+54}px">${label}</span>`
 return `<path d="${path}" stroke="${active?'#3466ff':'#a3afc1'}" stroke-width="${active?2.6:1.5}" marker-end="url(#arrow)"/>`
 }).join('')
 $('#world').innerHTML=`<svg width="1" height="1" style="overflow:visible;position:absolute" fill="none"><defs><marker id="arrow" markerWidth="7" markerHeight="7" refX="5" refY="3" orient="auto" markerUnits="userSpaceOnUse"><path d="M0 0L6 3L0 6Z" fill="#91a1b8"/></marker></defs>${lines}</svg>`+labels+nodes.map(n=>
 `<button data-a="node:${n.Name}" class="node ${n.Name===selected?'selected':''} ${n.added?'added':''} ${trace?.includes(n.Name)?'visited':''}" style="left:${n.x}px;top:${n.y}px"><span class="tile ${n.color}">${icon(n.ico)}</span><div><b>${n.title}</b><small>${info[n.Name]?n.Name+'()':'return'}</small></div>${n.added?'<em>新增</em>':''}</button>`).join('')
 transform()
}
const esc=s=>s.replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;')
function code(start,end,full=false){
 const n=find(selected)
 return snap.Source.slice(start-1,end).map((s,i)=>{
 let line=start+i,ref=full&&nodes.find(t=>t.Line===line)
 return `<div ${ref?'data-a="node:'+ref.Name+'"':''} class="line ${line>=n.Line&&line<=n.End?'hl':''}"><u>${line}</u>${esc(s).replace(/\b(if|return|func|package|type|interface|string|bool)\b|\w+(?=\()|"[^"]*"/g,(m,k)=>'<span class="'+(k?'kw':m.startsWith('"')?'str':'fn')+'">'+m+'</span>')}</div>`
 }).join('')
}
function detail(){
 let n=find(selected),out=edges.filter(e=>e[0]===selected).sort((a,b)=>a[2]==='是'?-1:1)
 $('article').innerHTML=`<div class="panelTitle">节点详情${btn('close',icon('x'),'','收起详情')}</div><div class="inner"><div class="title"><span class="tile ${n.color}">${icon(n.ico)}</span><div><h3>${n.title}</h3><small>${n.kind}</small></div></div><p>${n.desc}</p>
 <h4>源码位置</h4>${btn('source',icon('file-code-2')+'order.go'+(version?'.base':'')+':'+n.Line+icon('arrow-right'),'link')}
 <div class="snippet"><div class="bar">Go ${btn('copy',icon('copy'),'','复制代码')}</div>${code(n.Line,n.End)}</div>
 ${out.length?'<h4>'+(n.Branch?'条件分支':'下一步')+'</h4>'+out.map(([,id,l])=>btn('node:'+id,(l?`<span class="tag ${l==='是'?'green':'gray'}">${l}</span>`:icon('corner-down-right'))+find(id).title+icon('chevron-right'),'next')).join(''):''}
 <h4>所属函数</h4><code>${flows[index][2]}()</code><div class="proof">${icon('check-circle-2')} Go AST 解析 · 示例源码</div></div>`
}
function focusNode(force=false){
 let n=find(selected),px=x+n.x*zoom,py=y+n.y*zoom
 if(force||px<112||px>view.clientWidth-112||py<45||py>view.clientHeight-(trace?180:100)){
 x=view.clientWidth/2-n.x*zoom;y=view.clientHeight*.43-n.y*zoom;transform()
 }
}
function select(id,focus=true){
 selected=id
 if(mode===1){document.body.classList.remove('closed');render();return}
 document.body.classList.remove('closed')
 draw();detail();refresh();if(focus)focusNode()
}
function advance(id){
 clearTimeout(timer)
 trace.push(id);select(id)
 let out=edges.filter(e=>e[0]===id)
 $('#sim').innerHTML=out.length>1?({ValidateUser:'用户校验通过',LockStock:'库存锁定成功',Authorize:'支付授权通过',HasStock:'库存充足'}[id]||find(id).title)+'？'+out.map(([,to,l])=>btn('go:'+to,l,l==='是'?'primary':'')).join(''):out.length?'模拟执行中…':find(id).title+' · 已结束'+btn('run','重新模拟','primary')
 if(out.length===1)timer=setTimeout(()=>advance(out[0][1]),650)
}
function stop(){clearTimeout(timer);trace=null}
function scale(z,cx=view.clientWidth/2,cy=view.clientHeight/2){
 z=Math.max(.25,Math.min(2,z));x=cx+(x-cx)*z/zoom;y=cy+(y-cy)*z/zoom;zoom=z;transform()
}
function search(){
 dialog.innerHTML='<input placeholder="搜索接口、业务节点或函数…" autofocus><div></div>'
 const input=$('dialog input')
 input.oninput=()=>{
 const q=input.value.trim().toLowerCase()
 $('dialog div').innerHTML=flows.flatMap(([,name,fn,path],i)=>{
 let items=data[0].Flows[fn].flatMap(n=>[n,...n.Branch||[]])
 return items.filter((n,k)=>(k===0&&[name,fn,path].join().toLowerCase().includes(q))||(q&&[n.Name,info[n.Name]?.[0]].join().toLowerCase().includes(q))).map(n=>btn('hit:'+i+':'+n.Name,name+' / '+(info[n.Name]?.[0]||n.Name)))
 }).join('')||'<p>未找到匹配结果</p>'
 }
 input.oninput();input.onkeydown=e=>{if(e.key==='Enter')$('dialog button')?.click()};dialog.showModal()
}
dialog.onclick=e=>{if(e.target===dialog)dialog.close()}
document.onclick=async e=>{
 const el=e.target.closest('[data-a]');if(!el)return
 const [a,v,w]=el.dataset.a.split(':')
 const i=+a.at(-1)
 if(a==='open'){stop();render();return openProject()}
 if(a==='search')return search()
 if(a==='copy'){
 let n=find(selected);await navigator.clipboard.writeText(snap.Source.slice(n.Line-1,n.End).join('\n'));el.innerHTML=icon('check');refresh();return
 }
 if(a==='node'){if(trace){stop();render()}return select(v,!el.classList.contains('node'))}
 if(a==='go')return advance(v)
 if(a==='run'){stop();trace=[];render(true);return advance(steps[0].Name)}
 if(a==='focus')return focusNode(true)
 if(['plus','minus','reset'].includes(a))return scale(a==='reset'?1:zoom*(a==='plus'?1.15:1/1.15))
 if(a==='fit'){
 let left=Math.min(...nodes.map(n=>n.x))-116,right=Math.max(...nodes.map(n=>n.x))+116,h=nodes.at(-1).y+100
 zoom=Math.min(1.3,view.clientWidth/(right-left),(view.clientHeight-68)/h)
 x=view.clientWidth/2-(left+right)*zoom/2;y=50*zoom;transform();return
 }
 stop()
 if(a.startsWith('group')){if(fold.has(i))fold.delete(i);else fold.add(i);return render()}
 if(a.startsWith('mode')){mode=i;version=0}
 if(a==='base'||a==='main')version=+(a==='base')
 if(a==='source'){mode=mode===1?0:1;version=0}
 if(a==='side')document.body.classList.toggle('noSide')
 if(a==='close')document.body.classList.add('closed')
 if(a==='full')document.body.classList.toggle('full')
 if(a.startsWith('flow')||a==='hit'){
 dialog.close();index=a==='hit'?+v:i;mode=version=0;selected=w||'';document.body.classList.remove('closed')
 }
 render(true);if(mode!==1&&a!=='stop')focusNode()
}
let drag
view.onpointerdown=e=>{
 if(mode===1||e.target.closest('button,#sim'))return
 drag=[e.clientX-x,e.clientY-y];view.setPointerCapture(e.pointerId)
}
view.onpointermove=e=>{if(drag){x=e.clientX-drag[0];y=e.clientY-drag[1];transform()}}
view.onlostpointercapture=()=>drag=null
view.onwheel=e=>{
 if(mode===1)return
 e.preventDefault()
 if(e.ctrlKey||e.metaKey){let r=view.getBoundingClientRect();scale(zoom*Math.exp(-e.deltaY*.01),e.clientX-r.x,e.clientY-r.y)}
 else{x-=e.deltaX;y-=e.deltaY;transform()}
}
window.onkeydown=e=>{
 if(viewing())return
 if((e.metaKey||e.ctrlKey)&&e.key==='k'){e.preventDefault();search()}
 if(e.key==='Escape'&&!dialog.open){stop();document.body.classList.remove('full');render(true)}
}
window.onresize=()=>{if(mode!==1){home();transform()}}
render(true)
