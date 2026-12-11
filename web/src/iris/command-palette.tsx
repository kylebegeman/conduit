import { isCompositionKey } from "./internal/composition.js";
import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from "react";
import { Dialog, KeyboardShortcut } from "./react.js";
import { Icon } from "./icons.js";
import { moveOption, rankOptions } from "./internal/listbox.js";

export type CommandPaletteItem = {
  readonly id: string;
  readonly label: string;
  readonly group: string;
  readonly keywords?: readonly string[];
  readonly description?: string;
  readonly icon?: ReactNode;
  readonly shortcut?: string;
  readonly disabled?: boolean;
  readonly onSelect: () => void;
};
export type CommandPaletteProps = {
  readonly open: boolean;
  readonly query: string;
  readonly onQueryChange: (query:string) => void;
  readonly items: readonly CommandPaletteItem[];
  readonly onClose: () => void;
  readonly title?: string;
  readonly inputLabel?: string;
  readonly placeholder?: string;
  /** False when the host already ranked async search results. */
  readonly filter?: boolean;
  readonly loading?: boolean;
  readonly error?: string;
  readonly onRetry?: () => void;
  readonly emptyMessage?: string;
  /** A host can close directly, preserving capture words, instead of clearing first. */
  readonly escapeClearsQuery?: boolean;
  /** Host-owned query control. Unconsumed keys bubble to the palette's result navigation. */
  readonly input?: ReactNode;
  readonly footer?: ReactNode;
  readonly className?: string;
};

/** The host owns fetching, global shortcuts and authority. Options have no nested controls. */
export function CommandPalette({open,query,onQueryChange,items,onClose,title="Command palette",inputLabel="Search commands",placeholder="Search or choose a command",filter=true,loading=false,error,onRetry,emptyMessage="No matching commands.",escapeClearsQuery=true,input,footer,className=""}:CommandPaletteProps) {
  const id=useId(),list=useRef<HTMLDivElement>(null);
  const ranked=useMemo(()=>filter?rankOptions(items,query):[...items],[items,query,filter]);
  const groups=useMemo(()=>{
    const buckets=new Map<string,CommandPaletteItem[]>();
    for(const item of ranked){const group=buckets.get(item.group)??[];group.push(item);buckets.set(item.group,group);}
    return [...buckets];
  },[ranked]);
  const ordered=groups.flatMap(([,group])=>group);
  const [active,setActive]=useState("");
  const first=ordered.find(item=>!item.disabled)?.id??"";
  const current=ordered.find(item=>item.id===active&&!item.disabled)?.id??first;
  const positions=new Map(ordered.map((item,index)=>[item.id,index]));
  const optionID=(key:string)=>`${id}-option-${positions.get(key)}`;
  useEffect(()=>{if(open)setActive(first);},[open,query]);
  useEffect(()=>{
    if(!open)return;
    const option=[...list.current?.querySelectorAll<HTMLElement>("[role=option]")??[]].find(node=>node.dataset.key===current);
    option?.scrollIntoView?.({block:"nearest"});
  },[open,current]);
  function select(item:CommandPaletteItem|undefined){if(!item||item.disabled)return;onClose();item.onSelect();}
  return <Dialog open={open} title={title} onClose={onClose} className={`iris-command-palette ${className}`} size="lg" closeLabel="Close command palette"
    toolbar={input ?? <div className="iris-command-search"><Icon name="search" size={20}/><label className="iris-sr-only" htmlFor={`${id}-input`}>{inputLabel}</label>
      <input id={`${id}-input`} role="combobox" data-autofocus="" aria-autocomplete="list" aria-expanded={open} aria-controls={`${id}-list`} aria-activedescendant={current?optionID(current):undefined}
        autoComplete="off" spellCheck={false} value={query} placeholder={placeholder} onChange={event=>onQueryChange(event.target.value)}/></div>}
    footer={footer}
    onKeyDown={event=>{
      event.stopPropagation();
      if(event.defaultPrevented||isCompositionKey(event.nativeEvent)||event.metaKey||event.ctrlKey||event.altKey)return;
      if(event.key==="Escape"){event.preventDefault();if(escapeClearsQuery&&query)onQueryChange("");else onClose();}
      else if((event.target instanceof HTMLInputElement||event.target===list.current)&&(event.key==="ArrowDown"||event.key==="ArrowUp")){event.preventDefault();setActive(moveOption(ordered,current,event.key==="ArrowDown"?1:-1));}
      else if((event.target instanceof HTMLInputElement||event.target===list.current)&&event.key==="Enter"&&!event.repeat){event.preventDefault();select(ordered.find(item=>item.id===current));}
    }}>
    <p className="iris-command-status" role="status" aria-live="polite" aria-atomic="true">{loading?"Searching…":`${ordered.filter(item=>!item.disabled).length} available ${ordered.filter(item=>!item.disabled).length===1?"result":"results"}`}</p>
    {error?<div className="iris-command-problem" role="alert">{error}{onRetry?<button className="iris-btn iris-outline iris-sm" onClick={onRetry}>Retry</button>:null}</div>:null}
    <div id={`${id}-list`} ref={list} role="listbox" tabIndex={0} aria-activedescendant={current?optionID(current):undefined} aria-label="Commands and results" aria-busy={loading||undefined} className="iris-command-list">
      {groups.map(([group,options])=><div role="group" aria-label={group} key={group}><p className="iris-command-group" role="presentation">{group}</p>
        {options.map(item=><div id={optionID(item.id)} key={item.id} data-key={item.id} role="option" aria-selected={item.id===current} aria-disabled={item.disabled||undefined} className="iris-command-option"
          onMouseDown={event=>event.preventDefault()} onPointerMove={()=>{if(!item.disabled)setActive(item.id);}} onClick={()=>select(item)}>
          {item.icon?<span className="iris-command-icon" aria-hidden="true">{item.icon}</span>:null}<span className="iris-command-words"><strong>{item.label}</strong>{item.description?<small>{item.description}</small>:null}</span>
          {item.shortcut?<KeyboardShortcut keys={item.shortcut.split("+")}/>:null}
        </div>)}
      </div>)}
    </div>
    {!ordered.length&&!loading&&!error?<p className="iris-command-empty">{emptyMessage}</p>:null}
  </Dialog>;
}
