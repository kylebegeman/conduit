type NamedOption = { readonly label: string; readonly keywords?: readonly string[]; readonly disabled?: boolean };
const normalized = (value: string) => value.normalize("NFKC").toLocaleLowerCase().trim().replace(/\s+/g," ");

/** Stable local ranking. Async server results can bypass it without losing navigation. */
export function rankOptions<T extends NamedOption>(items: readonly T[], query: string): T[] {
  const needle=normalized(query);
  if(!needle)return [...items];
  return items.map((item,index)=>{
    const label=normalized(item.label),words=needle.split(" "),text=normalized([item.label,...(item.keywords??[])].join(" "));
    const score=label===needle?100:label.startsWith(needle)?80:label.includes(needle)?60:words.every(word=>text.includes(word))?20:0;
    return {item,index,score};
  }).filter(row=>row.score>0).sort((a,b)=>b.score-a.score||a.index-b.index).map(row=>row.item);
}

export function moveOption<T extends NamedOption & {readonly id:string}>(items:readonly T[],active:string,step:1|-1):string {
  const available=items.filter(item=>!item.disabled);
  if(!available.length)return "";
  const position=available.findIndex(item=>item.id===active);
  if(position<0)return available[step>0?0:available.length-1].id;
  return available[Math.max(0,Math.min(available.length-1,position+step))].id;
}
