// Each opening owns its listeners. A reused <dialog> can receive the old
// asynchronous close event after the next editor has already been mounted.
const sessions=new WeakMap();
const choices=['kind','output','mode','provider'];
const controls='input,textarea,select,button[aria-pressed="true"]';

// Browsers normalize line endings in textarea.value. Preserve the exact
// source for untouched fields, including signed bodies and command stdin.
// Assigning the initial value also avoids the leading LF removed by HTML.
const originals=new WeakMap();
export function setFieldText(el,raw=''){
  el.value=raw;
  if(el.tagName!=='TEXTAREA'||el.value===raw)originals.delete(el);
  else originals.set(el,{raw,normalized:el.value});
}
export function fieldText(el){
  const saved=originals.get(el);
  return saved&&saved.normalized===el.value?saved.raw:el.value;
}

// Compare the actual controls, including invalid/incomplete values. Calling
// the task serializer would trigger validation, focus changes and side effects.
function values(root) {
  const result=[];
  for(const el of root.querySelectorAll(controls)){
    if(el.readOnly || el.hasAttribute('data-transient'))continue;
    if(el.tagName==='BUTTON'){
      const key=choices.find(k=>Object.hasOwn(el.dataset,k));
      if(key)result.push(key,el.dataset[key]);
      continue;
    }
    const pair=el.closest('.pair');
    if(pair&&!pair.classList.contains('arg')&&!pair.querySelector('.pair-key').value&&!pair.querySelector('.pair-val').value)continue;
    if(el.type==='checkbox'||el.type==='radio'){
      if(el.checked)result.push(el.id||el.dataset.channelId||el.dataset.nEvent||el.name,el.value);
      continue;
    }
    result.push(el.id||el.dataset.net||el.dataset.n||el.name,fieldText(el));
    if(el.validity?.badInput)result.push('badInput');
  }
  return result;
}
const equal=(a,b)=>a.length===b.length&&a.every((v,i)=>v===b[i]);
function draftState(dialog,signal){
  const panels=[...dialog.querySelectorAll('#editor [data-panel]')];
  if(!panels.length&&!dialog.querySelector('[data-draft]'))return;
  const groups=panels.length ? panels.map(el=>{
    const tab=dialog.querySelector('[data-tab="'+el.dataset.panel+'"]');
    return {el,tab,label:tab.textContent.trim()};
  }) : [{el:dialog}];
  const read=({el})=>{
    const current=values(el);
    if(el.dataset.panel==='trigger')current.push(dialog.querySelector('#enabled').checked);
    return current;
  };
  for(const g of groups)g.initial=read(g);
  const changes=()=>groups.filter(g=>!equal(read(g),g.initial));
  // This text never contains values. Secret inputs stay in the live form.
  const badge=dialog.querySelector('[data-unsaved]');
  if(badge){
    let frame=0;
    const render=()=>{
      frame=0;
      if(!dialog.open)return;
      const changed=changes();
      badge.hidden=!changed.length;
      for(const g of groups)g.tab?.toggleAttribute('data-changed',changed.includes(g));
    };
    const schedule=()=>{if(!frame)frame=requestAnimationFrame(render)};
    for(const event of ['input','change','click','draftchange'])dialog.addEventListener(event,schedule,{signal});
    signal.addEventListener('abort',()=>cancelAnimationFrame(frame),{once:true});
  }
  window.addEventListener('beforeunload',event=>{
    if(!dialog.open||!changes().length)return;
    event.preventDefault();
    event.returnValue=true;
  },{signal});
  return changes;
}

function outside(dialog,event){
  if(event.target!==dialog)return false;
  const box=dialog.getBoundingClientRect();
  return event.clientX<box.left||event.clientX>=box.right||event.clientY<box.top||event.clientY>=box.bottom;
}

export function manageDialog(dialog,confirmDiscard){
  sessions.get(dialog)?.abort();
  const lifecycle=new AbortController();
  const {signal}=lifecycle;
  sessions.set(dialog,lifecycle);
  let changes,asking=false,press=null,tap=false,priorFocus;
  // Callers finish populating select options, dynamic rows and defaults in
  // this turn. Take the baseline before the first user interaction.
  queueMicrotask(()=>{
    if(dialog.open&&!signal.aborted)changes=draftState(dialog,signal);
  });
  const dismiss=async(previous)=>{
    if(asking||!dialog.open||signal.aborted||dialog.hasAttribute('aria-busy'))return;
    const modified=changes?.()||[];
    if(!modified.length){dialog.close();return}
    asking=true;
    const last=previous||document.activeElement;
    const selection=last?.selectionStart==null?null:[last.selectionStart,last.selectionEnd,last.selectionDirection];
    try{
      const discard=await confirmDiscard(modified.map(g=>g.label).filter(Boolean));
      if(signal.aborted||!dialog.open)return;
      if(discard)dialog.close();
      else if(last&&dialog.contains(last)){
        last.focus({preventScroll:true});
        if(selection&&last===document.activeElement)last.setSelectionRange(...selection);
      }
    }finally{asking=false}
  };
  dialog.addEventListener('cancel',ev=>{ev.preventDefault();dismiss()},{signal});
  dialog.addEventListener('pointerdown',ev=>{
    tap=false;
    // Pointerdown on the backdrop moves focus onto the dialog itself.
    // Keep the previous field so continuing also restores the caret.
    priorFocus=document.activeElement;
    press=ev.isPrimary&&ev.button===0&&outside(dialog,ev)?ev:null;
  },{signal});
  dialog.addEventListener('pointermove',ev=>{
    if(press&&(Math.hypot(ev.clientX-press.clientX,ev.clientY-press.clientY)>=9||!outside(dialog,ev)))press=null;
  },{signal});
  dialog.addEventListener('pointercancel',()=>{press=null;tap=false;priorFocus=null},{signal});
  dialog.addEventListener('pointerup',ev=>{
    tap=press?.pointerId===ev.pointerId&&outside(dialog,ev)&&
      Math.hypot(ev.clientX-press.clientX,ev.clientY-press.clientY)<9;
    press=null;
  },{signal});
  // Closing on click (not pointerdown) prevents a click from landing on
  // a control behind the dialog. Dragging out from a field is ignored.
  dialog.addEventListener('click',ev=>{
    const close=ev.target.closest('[data-dismiss]')||(tap&&outside(dialog,ev));
    tap=false;
    if(close){ev.preventDefault();dismiss(ev.detail?priorFocus:null)}
    priorFocus=null;
  },{signal});
  dialog.addEventListener('close',()=>{
    if(dialog.open)return;
    lifecycle.abort();
    sessions.delete(dialog);
    dialog.removeAttribute('aria-busy');
  },{signal});
}

// A save may outlive a render. Only touch the dialog that started it.
export function saving(button){
  const dialog=button.closest('dialog');
  if(!dialog)return ()=>{};
  const session=sessions.get(dialog);
  const focus=document.activeElement;
  const areas=[...dialog.children].filter(el=>!el.inert);
  dialog.setAttribute('aria-busy','true');
  button.classList.add('pending');
  for(const area of areas)area.inert=true;
  return ()=>{
    if(session!==sessions.get(dialog))return;
    dialog.removeAttribute('aria-busy');
    button.classList.remove('pending');
    for(const area of areas)area.inert=false;
    if(dialog.open&&dialog.contains(focus)&&(document.activeElement===document.body||document.activeElement===dialog)){
      focus.focus({preventScroll:true});
    }
  };
}
