// @ts-nocheck
/* eslint-disable */
/**
 * 「唤星」按钮的星云玻璃动效，照搬逸凡给的《唤星按钮组.html》，只改了三处：
 * 玻璃底图全页共用一张、可以暂停（禁用或演出时停帧）、卸载时清掉监听和动画。
 * el 里要有两个 canvas（底图、星尘）和一个 svg 文字层，data-mode 为 free / one / ten。
 */
export interface SummonButtonHandle {
  setActive(active: boolean): void
  dispose(): void
}

let glassCanvas: HTMLCanvasElement | null = null
let glassReady = false
function getGlass() {
  if (!glassCanvas) {
    glassCanvas = document.createElement('canvas')
    glassCanvas.width = 1800
    glassCanvas.height = 520
  }
  return glassCanvas
}

export function mountSummonButton(el: HTMLElement): SummonButtonHandle {
const glass=getGlass();
const mode=el.dataset.mode, free=mode==='free', ten=mode==='ten';
const [base,sky]=el.querySelectorAll('canvas');
const W=1800,H=520, C=sky.getContext('2d'), B=base.getContext('2d');
const {sin,cos,sqrt,abs,max,min,exp,pow,PI}=Math, TAU=2*PI;
const clamp=n=>min(1,max(n,0)), bell=(x,w)=>exp(-(x*x)/(w*w));
let seed=ten?1733:free?662:963;
function rand(){seed=Math.imul(1664525,seed)+1013904223|0;return (seed>>>0)/4294967296}
const normal=()=>rand()+rand()+rand()+rand()-2;
// Elliptic end caps and a planar window. Each light strip has its own dispersion.
function crystal(){
  const data=B.createImageData(W,H), buf=data.data;
  for(let y=0;y<H;y++)for(let x=0;x<W;x++){
    const dx=x-900,dy=y-260,ax=abs(dx),ay=abs(dy);
    const u=max(0,ax-588)*.81, d=216-sqrt(u*u+dy*dy);
    if(d < -39)continue;
    const edge=max(-1,min(1,dy/86)), L=dx<0,top=dy<0;
    const ix=4*(x+y*W);
    let r=0,g=0,b=0;
    function add(s,R,G,B){r+=s*R;g+=s*G;b+=s*B}
    const hi=clamp(-dy/121),lo=clamp(dy/136);
    const bottom=bell(x-911,389)*lo;
    const flare=bell(x-909,98)*lo;
    const blues=bell(x-237,162)*hi;
    const sun=bell(x-1647,82)*lo;
    if(d>=0){
      const shade=bell(d-39,59), wave=sin(x*.011+edge*.8);
      add(1.0,4,8,15);add(shade,3,6,12);add(.5+.5*wave,1,2,4);
      add(bell(d-68,65)*bell(x-1599,204)*lo,10,15,25);
      add(bell(d-36,31)*bottom,24,10,3);
      add(bell(d-29,12)*blues,47,66,99);
      if(d<108){
        // Dark bevel; thin, spectrally split internal reflections.
        const e=bell(d-16,11);
        add(e,-7,-10,-14);
        const a=.5+.5*sin(.014*x+edge*2.1+y*.018);
        const h=.5+.5*cos(.028*x-.042*y);
        const k=.5+.5*sin(x*.004+y*.056);
        const split=1.7*bell(d-23,25)*(1+u*.012);
        const ribbon=22+12*sin(y*.027+x*.008)+wave*3;
        add(bell(d-ribbon,8)*k,25,24,42);
        const z=d-(10+4*wave+cos(y*.036)*6);
        add(bell(z-split,1.45)*a,89,12,8);
        add(bell(z,2.4)*a,10,40,20);
        add(bell(z+split,2.4)*a,4,22,115);
        add(bell(d-4,4)*(.25+a),26,42,83);
        const amber=hi*bell(x-1617,91)+lo*bell(x-141,77);
        add(bell(d-4.7,2.2)*amber,241,128,13);
        add(bell(d-6,9)*amber,68,30,2);
        add(bell(d-19+sin(x/28)*3,3)*amber,120,66,13);
        add(bell(d-3.2,1.5)*(.12+h)*bell(x-1180,326)*hi,94,47,9);
        add(bell(d-8,1.4)*hi*bell(x-1438,253),131,67,8);
        add(bell(d-8,5)*lo*bell(x-408,126),99,36,0);
        add(bell(d-8,2)*lo*bell(x-354,48),131,118,47);
        add(bell(d-1.1,1.0)*(.28+k),80,96,137);
        add(bell(d-2.2-h*3.3,1.1)*a,210,137,25);
        add(bell(d-7.7,1.0)*h*h,141,169,207);
        add(bell(d-14+wave*3,2.0)*a*a,56,33,11);
        add(bell(d-25+k*7,4)*h*h,21,34,68);
        add(bell(d-35+wave*5,3)*(.1+a*.3),69,90,137);
        add(bell(d-36+sin(x*.006)*1.6,1.12)*a,133,98,49);
        add(bell(d-37,1.55)*bell(x-920,214),121,102,71);
        const side=pow(u/216,2);
        add(bell(d-32+6*sin(y*.06),7)*side,39,24,21);
        add(bell(d-16+7*sin(y*.04),2.2)*side,62,53,42);
        add(bell(d-6.5,1.5)*blues,187,212,267);
        add(bell(d-24,14)*blues,44,64,118);
        add(bell(d-35,24)*blues,33,49,79);
        // Tapered reflection of a softbox on the upper left.
        const taper=hi*clamp((462-x)/238)*clamp((x-102)/62);
        const center=30+8*bell(x-178,68);
        if(top&&L){
          const t=(d-center)/(1+10*taper);
          add(clamp((1-abs(t))*5)*clamp(taper*4),127,146,179);
          add(bell(t,2)*taper,53,66,82);
          add(bell(d-10,2.3)*blues,149,172,187);
          add(bell(d-5,1.2)*bell(x-123,68)*hi,232,147,60);
        }
        if(!top){
          add(bell(d-13,12)*bottom,77,37,12);
          add(bell(d-7,4)*bottom,177,74,9);
          add(bell(d-8,1.6)*bottom,155,166,84);
          add(bell(d-2.2,1.2)*(.32*lo+bottom),147,87,20);
          add(bell(d-18+wave,2.5)*(.2+h)*lo*bell(x-898,614),38,35,26);
          add(bell(d-31,1.7)*a*lo,105,73,40);
          add(bell(d-26,11)*sun,45,65,96);
          add(bell(d-29+wave*5,5)*sun,92,143,168);
          add(bell(d-22,3)*sun,104,27,78);
          add(bell(d-8,8)*sun,183,96,25);
          add(bell(d-8,3)*sun,167,159,103);
          add(bell(d-16,13)*bell(x-128,52)*lo,21,55,92);
        }
      }
      add((rand()-.5)*1.9,1,1,1);
    }
    add(bottom*bell(d-7,13),47,22,6);add(flare*bell(d-7,24),79,44,14);
    add(flare*bell(d-7,5),130,113,76);add(bell(x-908,26)*bell(y-468,6),139,155,147);
    add(sun*bell(d-7,18),50,28,12);
    if(d<0)add(1,6,6,10);
    buf[ix]=r;buf[ix+1]=g;buf[ix+2]=b;buf[ix+3]=255*clamp((d+39)*.06)
  }
  glass.getContext("2d").putImageData(data,0,0);
}
if(!glassReady){crystal();glassReady=true;}
const image=glass.getContext('2d').getImageData(0,0,W,H);
if(!ten){
 const rgba=image.data;
 for(let j=0;j<rgba.length;j+=4){
   const r=rgba[j],g=rgba[j+1],b=rgba[j+2];
   if(free){
     rgba[j]=r*.39+g*.30+b*.055;
     rgba[j+1]=r*.34+g*.61+b*.13;
     rgba[j+2]=r*.51+b*.77+g*.13;
   }else{
     rgba[j]=r*.51+g*.28+b*.29;
     rgba[j+1]=r*.28+g*.64+b*.03;
     rgba[j+2]=r*.52+g*.28+b*.80;
   }
 }
}
B.putImageData(image,0,0);
seed=ten?1733:free?662:963;
const sizeSky=()=>{
 const scale=min(1,max(.36,el.clientWidth*(window.devicePixelRatio||1)*1.35/W));
 sky.width=Math.round(W*scale); sky.height=Math.round(H*scale);
 C.setTransform(sky.width/W,0,0,sky.height/H,0,0);
};
sizeSky();
// Additive star sprites. The small disk is inclined to the line of sight.
function sprite(size,stops){
  const cv=document.createElement('canvas');cv.width=cv.height=size;
  const c=cv.getContext('2d'),r=size/2,g=c.createRadialGradient(r,r,0,r,r,r);
  for(const [n,color] of stops){
    const h=color.slice(1,7);
    const pal=free?['e9ffff','a2e5ff','6ccfff','549fff','87bcda','81b3e6','76aace','f6ffff','c4faff','8cdfff','58b6ff','4399e9','3b90ed','eeffff','c0f2ff','6acbff']:['f8ecff','dab0ff','b798ff','ae7cff','a88bde','ad8cdb','a78dd2','fff6ff','fbe3ff','d4afff','b589ff','c690ff','9664f8','fff4ff','e3ceff','ae82fa'];
    const index=['ffe1a4','ffb969','ffac62','ff9f57','c9a484','b39379','8b7770','fffce3','ffedb7','ffb54d','ffaa48','fa9e39','dd7b22','fff9dc','ffd899','ff9225'].indexOf(h);
    g.addColorStop(n,ten||index<0?color:'#'+pal[index]+color.slice(7));
  }
  c.fillStyle=g;c.fillRect(0,0,size,size);return cv;
}
const glow=sprite(192,[[0,'#ffe1a4'],[.16,'#ffb969a4'],[.42,'#ffac623e'],[1,'#ff9f5700']]);
const mist=sprite(64,[[0,'#c9a484'],[.35,'#b393794c'],[1,'#8b777000']]);
const spark=sprite(80,[[0,'#fffce3'],[.07,'#ffedb7'],[.14,'#ffb54dd1'],[.26,'#ffaa483a'],[.6,'#fa9e3910'],[1,'#dd7b2200']]);
const mote=sprite(16,[[0,'#fff9dc'],[.38,'#ffd899'],[1,'#ff922500']]);
function dab(s,x,y,w,h,a){if(a<=.002)return;C.globalAlpha=min(a,1);C.drawImage(s,x-w*.5,y-h*.5,w,h)}
function star(x,y,size,light){
  dab(glow,x,y,81*size,81*size,.25*light);
  dab(spark,x,y,68*size,68*size,light);
  dab(mote,x,y,114*size,2.8*size,light);
  dab(mote,x,y,2.7*size,116*size,light);
  dab(mote,x,y,8*size,8*size,light)
}
// Each luminous object is rendered separately from the moving dust.
function sphere(isMoon) {
  const img=document.createElement('canvas');
  img.width=img.height=240;
  const ctx=img.getContext('2d'), raw=ctx.createImageData(240,240);
  for(let v=0;v<240;v++) for(let u=0;u<240;u++) {
    const x=(u-120)/114, y=(v-120)/114, dist=sqrt(x*x+y*y);
    if(dist>1)continue;
    const z=sqrt(1-dist*dist);
    const daylight=clamp((isMoon?-.81:-.69)*x-.54*y+(isMoon?-.47:.29)*z);
    const atmosphere=pow(1-z,3), scatter=pow(daylight,.53);
    const n=isMoon?(.95+.07*sin(x*19+sin(13*y))*cos(12*y)+.14*(rand()-.5)+.055*sin(x*32+y*21))
      :(.90+.06*sin(y*30+z*.65)+.06*sin(y*65+sin(19*y+z))+.045*sin(y*113)+.07*(rand()-.5));
    const j=(v*240+u)*4;
    const shine=255*n*scatter;
    const light=atmosphere*(isMoon?108:156);
    raw.data[j]=7+shine*(isMoon?.88:.91)+light*.76;
    raw.data[j+1]=12+shine*(isMoon?1:.76)+light*.95;
    raw.data[j+2]=27+shine*1.38+light;
    raw.data[j+3]=255*clamp((1-dist)*80);
  }
  ctx.putImageData(raw,0,0);
  return img;
}
const bodyMap=ten?null:sphere(free);
const orbit=Array.from({length:ten?0:1320},()=>[rand()*TAU,rand(),rand(),normal(),rand()]);
function celestial(t,burst){
  const x=(free?256:281)+px*11,y=278+py*7;
  C.save();
  C.translate(x,y);
  C.rotate(free?-.51+sin(t*.38)*.065:-.35+sin(t*.46)*.11);
  const pulse=1+.07*cos(t*1.75)+.17*over+burst*.43;
  dab(glow,0,0,350*pulse,296*pulse,.45);
  if(free){
    C.rotate(-.19+.14*sin(t*.65));
    for(let i=0;i<orbit.length;i++){
      const [a,r,s,n,l]=orbit[i],angle=a+t*(.095+.13*l);
      const rad=95+pow(r,2.1)*55+6*n;
      const size=s>.977?17:1+3.3*l;
      const energy=(.65+.35*sin(t*1.7+i))*(1-r*.7)*(.57+.38*cos(angle+1.7));
      dab(size>10?spark:mote,rad*cos(angle),rad*sin(angle),size,size,energy);
    }
    C.globalCompositeOperation='source-over';
    dab(bodyMap,0,0,190,190,1);
    C.globalCompositeOperation='lighter';
    // Grazing light at the crescent's horns.
    dab(glow,-63,-51,161,140,.37);
    star(-51,-72,.59+.16*cos(t*2),.91);
    star(46,10,.65+.08*cos(t*2.6),.89);
    C.rotate(.19-.14*sin(t*.65));
    const comet=t*.68;
    for(let i=0;i<44;i++){
      const a=comet-.009*i;
      dab(mote,124*cos(a),122*sin(a),5,4,.48*(1-i/44));
    }
    star(124*cos(comet),122*sin(comet),.54,.88);
  } else {
    const tilt=.27+.025*sin(t*.73)+py*.025;
    function rings(front){
      for(const [a,r,s,n,l] of orbit){
        const rad=94+54*r+2*n;
        const ang=a+t*.65*pow(112/rad,1.5), depth=sin(ang);
        if(front!==(depth>0))continue;
        const size=s>.977?14:1.9+2.8*l;
        const power=(r>.6&&r<.69?.1:.92)*(.57+.40*cos(ang*.8+r*19+t*1.27));
        dab(size>10?spark:mote,rad*cos(ang),rad*depth*tilt+n*1.5,size,size,power);
      }
      for(const r of [95,107,123,134,148]){
        C.beginPath();C.ellipse(0,0,r,r*tilt,0,front?0:PI,front?PI:TAU);
        C.globalAlpha=r===123?.94:.47; C.lineWidth=r===123?2.3:1.1;
        C.strokeStyle='#ffe4b3';C.stroke();
      }
    }
    rings(false);
    C.globalCompositeOperation='source-over';
    dab(bodyMap,0,0,161,161,1);
    C.globalCompositeOperation='lighter';
    rings(true);
    dab(glow,-58,-34,147,100,.43);
    const angle=t*.48-1.1;
    if(sin(angle)>0||abs(cos(angle))>.53)star(143*cos(angle),143*tilt*sin(angle),.53,1);
    star(-129,9,.6+.12*sin(t*1.9),.97);
    star(85,-97,.35+.09*sin(t*2),.93);
  }
  C.restore();
  if(burst>.001)star(x,y,2.25*burst,burst);
}

const disk=[],dust=[],fixed=[];
for(let i=0;i<(ten?4850:0);i++){
  const arm=i%4, r=12+pow(rand(),.91)*127;
  const spread=rand()<.24?1.3:.048;
  const theta=arm*TAU/4+normal()*spread+rand()*.07;
  const layer=rand();
  disk.push({r,theta,height:normal()*(1.55+r*.032)*(spread+.36),radius:normal()*2.2,
    size:rand(),phase:TAU*rand(),layer,power:(.26+rand()*.74)*pow(1-r/168,1.06)*(arm===1||arm===3?.36:1)})
}
// Three independent dust streams curved around the type.
const paths=[
[220,316,335,406,478,245,741,214,998,165,1366,53,1652,181],
[218,322,354,380,614,445,880,439,1166,440,1528,421,1650,294],
[214,319,108,294,117,174,277,211,344,226,235,314,440,157]
];
if(!ten){
  paths[0]=free?[254,273,382,350,482,228,796,155,1116,78,1430,118,1648,240]:[254,273,478,167,555,114,870,126,1320,144,1349,296,1654,280];
  paths[1]=free?[252,278,450,407,741,448,1012,417,1216,404,1497,366,1650,238]:[247,281,499,412,716,431,1030,422,1220,410,1422,379,1654,280];
}
function cubic(p,t){
  const j=t<.5?0:6; t=t*2-(j?1:0); const v=1-t;
  return [p[j]*v*v*v+3*p[j+2]*v*v*t+3*p[j+4]*v*t*t+p[j+6]*t*t*t,
          p[j+1]*v*v*v+3*p[j+3]*v*v*t+3*p[j+5]*v*t*t+p[j+7]*t*t*t]
}
for(let i=0;i<(ten?4000:1800);i++){
  const kind=ten?(i<1950?0:i<3230?1:2):i%2;
  const k=rand(), cloud=rand()<.17, depth=rand();
  dust.push({kind,u:rand(),speed:(kind===2?.034:.014)*(.65+depth),z:depth,
    spread:normal()*(rand()<.7?16:57),offset:normal()*27,phase:rand()*TAU,cloud,
    size:cloud?14+rand()*54:k<.011?17+rand()*22:1.3+pow(rand(),3)*3.8,
    power:(.18+rand()*.82)*(kind===2?.63:1)})
}
for(let i=0;i<510;i++)fixed.push([170+rand()*1450,94+rand()*307,rand()*TAU,1+rand()*2.7,rand()]);
let time=0,rotation=0,press=-10,over=0,aim=0,mx=0,my=0,px=0,py=0;
function draw(t){
  const age=t-press,burst=age>=0&&age<2?sin(min(1,age/.19)*1.57)*exp(-2.6*max(0,age-.19)):0;
  const phase=t+rotation;
  C.clearRect(0,0,W,H);C.globalCompositeOperation='lighter';
  for(const [x,y,p,s,l] of fixed){
    const a=.55+.45*sin(t*1.48+p);
    const f=.32+.68*clamp(abs(x-900)/500);
    dab(mote,x+px*8*l,y+py*4*l,s,s,l*f*a*.57)
  }
  for(const d of dust){
    const u=(d.u+phase*d.speed)%1;
    const [x,y]=cubic(paths[d.kind],u);
    const f=d.kind===0?1.25-1.17*bell(u-.47,.22):d.kind===1?.73:.45;
    const pul=.64+.36*sin(d.phase+t*(.9+d.z*1.8));
    const a=clamp(min(1-u,u)*12)*f*d.power*(1+.36*over+burst*.85);
    const yy=y+d.spread*(.78+.27*sin(16*u+d.phase))+sin(u*42+d.phase)*3+py*9*d.z;
    const xx=x+d.offset+px*16*d.z;
    if(yy<91||yy>441||Math.hypot(max(0,abs(xx-900)-588)*.81,yy-260)>189)continue;
    if(d.cloud)dab(mist,xx,yy,d.size*1.9,d.size*.58,a*.056);
    else dab(d.size>9?spark:mote,xx,yy,d.size,d.size,a*pul*(d.size>9?1.55:1.1));
  }
  const bx=(ten?225:free?256:281)+px*9,by=(ten?318:278)+py*5;
  if(ten){
  // Leading thread crossing the luminous core.
  for(let i=0;i<340;i++){
    const f=(i/340+phase*.062)%1;
    const x=222+340*f;
    const y=319+22*sin(f*4.8)-36*f+sin(i*34.6)*4+sin(f*11+phase)*3;
    const a=pow(1-f,1.6)*(.6+.4*sin(i*75+t));
    dab(mist,x,y,29,14,a*.088);
    if(i%7===0)dab(spark,x,y,12+sin(i)*8,12+sin(i)*8,a*1.85)
  }

  C.save();C.translate(bx,by);C.rotate(.13+py*.08);
  dab(mist,0,0,381,249,.26);
  dab(glow,0,0,228,150,.44);
  for(const s of disk){
    const r=s.r+s.radius, shear=1.7*pow(38/(r+20),.62);
    const theta=s.theta-5.6*Math.log(1+s.r/23)+phase*.56+sin(phase*.6+s.r*.03)*.16;
    const angle=theta+shear*.075*sin(phase*1.3+s.phase);
    let X=cos(angle)*r, Z=sin(angle)*r;
    const Y=Z*(.49+.035*py)+s.height;
    const lens=500/(500-Z*.56);
    const x=X*lens+Z*px*.052,y=Y*lens;
    const w=s.power*(.7+.30*sin(s.phase+t*2.45))*(1+.18*over+burst*.75);
    if(s.layer<.45){
      const f=(6+19*s.size)*lens;
      dab(mist,x,y,f,f*.68,w*.188);
    }else if(s.layer>.984){
      const f=10+s.size*24;
      dab(spark,x,y,f,f,w*2.1);
    }else{
      const f=(1+s.size*3.2)*lens;
      dab(mote,x,y,f,f,w*1.13);
    }
  }
  const pulse=1+.08*cos(t*2.3)+.18*over+burst*.7;
  dab(glow,0,0,124*pulse,70*pulse,.77);
  dab(glow,0,0,72*pulse,42*pulse,.97);
  dab(mote,0,0,32*pulse,17*pulse,1);
  C.restore();
  star(331+px*11,167+py*9,1+.14*sin(2.6*t),.89+.1*cos(t*3));
  }else{
    celestial(phase,burst);
    star(free?1441:1482,free?185:258,.68+.09*sin(t*1.8),.81);
    star(free?1560:1561,free?227:180,.33+.06*cos(t*2),.76);
  }
  star(1343+px*6,139+py*3,.35,.58+.4*sin(t*2));
  star(421,111,.24,.55+.4*cos(t*2.9));
  dab(glow,910,466,424,46,.15+.08*sin(t*1.8)+.25*over);
  if(over>.01){
    dab(glow,900+px*685,466,394,34,.31*over);
    dab(mote,900+px*685,467,175,4,.62*over);
  }
  if(age>=0&&age<1.65){
    const q=age/1.65;
    for(let i=0;i<120;i++){
      const u=clamp(q*1.38-i/306);
      const [x,y]=cubic(paths[i%2],u);
      const f=sin(PI*u)*burst;
      const size=i%9===0?37:7;
      dab(size>10?spark:mote,x+sin(i*3.18)*21,y+cos(i*47.27)*16,size,size,f)
    }
    dab(glow,bx,by,350*burst,257*burst,burst*.65);
    dab(mote,bx,by,310*burst,4,burst*.85);
    dab(glow,900,468,1430*burst,54,burst*.53);
  }
  C.globalAlpha=1;
}
const quiet=matchMedia('(prefers-reduced-motion: reduce)');
let frame=0,visible=true,last=0,active=true;
function loop(now){
  frame=0;
  if(document.hidden||!visible||!active)return;
  const dt=last?min(.06,(now-last)/1000):0;last=now;
  rotation+=dt*3.8*exp(-max(0,time-press)*2.8);
  time+=dt*(1+.46*over);
  const k=1-exp(-7*dt);
  over+=(aim-over)*k;px+=(mx-px)*k;py+=(my-py)*k;
  draw(time);
  if(!quiet.matches)frame=requestAnimationFrame(loop);
}
function wake(){if(!frame&&active&&visible&&!document.hidden){last=0;frame=requestAnimationFrame(loop)}}
// 先建观察器（可能抛错的都放前面），再挂监听：中途出错不会留下摘不掉的全局监听
const io=typeof IntersectionObserver!=='undefined'?new IntersectionObserver(([entry])=>{visible=entry.isIntersecting;wake()}):null;
const ro=typeof ResizeObserver!=='undefined'?new ResizeObserver(()=>{sizeSky();draw(time)}):null;
const onMove=e=>{
  if(quiet.matches||e.pointerType==='touch')return;
  const box=el.getBoundingClientRect();aim=1;
  mx=2*(e.clientX-box.left)/box.width-1;my=2*(e.clientY-box.top)/box.height-1;
};
const onLeave=()=>{aim=0;mx=my=0};
const onClick=()=>{if(!quiet.matches&&time-press>.28)press=time};
el.addEventListener('pointermove',onMove);
el.addEventListener('pointerleave',onLeave);
el.addEventListener('click',onClick);
quiet.addEventListener('change',wake);
document.addEventListener('visibilitychange',wake);
io?.observe(el);ro?.observe(el);
draw(0);wake();
return {
  setActive(v){
    if(active===v)return;
    active=v;
    if(!v){if(frame)cancelAnimationFrame(frame);frame=0;aim=0;mx=my=0;draw(time)}
    else wake();
  },
  dispose(){
    active=false;
    if(frame)cancelAnimationFrame(frame);frame=0;
    el.removeEventListener('pointermove',onMove);
    el.removeEventListener('pointerleave',onLeave);
    el.removeEventListener('click',onClick);
    quiet.removeEventListener('change',wake);
    document.removeEventListener('visibilitychange',wake);
    io?.disconnect();ro?.disconnect();
  }
};
}
