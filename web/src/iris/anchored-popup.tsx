import {useLayoutEffect,type RefObject} from "react";

/** One top-layer lifecycle and geometry observer, always in the popup's own document. */
export function useAnchoredPopup(anchor:RefObject<HTMLElement|null>,popup:RefObject<HTMLElement|null>,open:boolean,
 {side="bottom",align="start",anchorChild=false,edge=16,gap=6}:{side?:"top"|"bottom";align?:"start"|"center";anchorChild?:boolean;edge?:number;gap?:number}={}) {
 useLayoutEffect(()=>{
  const node=popup.current,wrapper=anchor.current;
  const button=anchorChild?wrapper?.firstElementChild??wrapper:wrapper;
  const view=node?.ownerDocument.defaultView;if(!open||!node||!button||!view)return;
  let topLayer=false;
  if(typeof node.showPopover==="function") {try {node.showPopover();topLayer=true;}catch{/* fixed fallback */}}
  node.dataset.fallback=String(!topLayer);
  const place=()=>{const a=button.getBoundingClientRect(),width=node.offsetWidth,height=node.offsetHeight;
   const below=a.bottom+gap,above=a.top-height-gap;
   const top=side==="top"?(above>=edge?above:below):(below+height<=view.innerHeight-edge||above<edge?below:above);
   const left=align==="center"?a.left+(a.width-width)/2:a.left;
   node.style.left=`${Math.round(Math.max(edge,Math.min(left,view.innerWidth-width-edge)))}px`;
   node.style.top=`${Math.round(Math.max(edge,Math.min(top,view.innerHeight-height-edge)))}px`;
  };place();const Observer=(view as Window & typeof globalThis).ResizeObserver;
  const observer=typeof Observer==="undefined"?null:new Observer(place);observer?.observe(node);observer?.observe(button);
  view.addEventListener("resize",place);view.addEventListener("scroll",place,true);
  return()=>{observer?.disconnect();view.removeEventListener("resize",place);view.removeEventListener("scroll",place,true);if(topLayer){try{node.hidePopover();}catch{/* already closed */}}};
 },[anchor,popup,open,side,align,anchorChild,edge,gap]);
}
