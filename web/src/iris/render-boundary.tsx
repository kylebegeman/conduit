import {Component,type ErrorInfo,type ReactNode} from "react";

export interface RenderBoundaryProps {
  children:ReactNode;
  fallback:(retry:()=>void)=>ReactNode;
  resetKey?:string|number;
  onError?:(error:Error,info:ErrorInfo)=>void;
}
/** Isolate a failed client view while the host retains its navigation and data. */
export class RenderBoundary extends Component<RenderBoundaryProps,{failed:boolean}> {
  state={failed:false};
  static getDerivedStateFromError(){return {failed:true};}
  componentDidCatch(error:Error,info:ErrorInfo){this.props.onError?.(error,info);}
  componentDidUpdate(previous:Readonly<RenderBoundaryProps>){
    if(previous.resetKey!==this.props.resetKey&&this.state.failed)this.setState({failed:false});
  }
  private retry=()=>this.setState({failed:false});
  render(){return this.state.failed ? this.props.fallback(this.retry):this.props.children;}
}
