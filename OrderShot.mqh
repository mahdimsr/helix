// Included by GoBridge.mq5. Only one temporary chart is active at a time.
struct ShotJob {
   string symbol, caption;
   ulong id, order, deal;
   ENUM_TIMEFRAMES tf;
   double entry, tp, sl;
};
ShotJob jobs[];
long shotChart=0;
int shotAge=0, shotStage=0;
string shotFile="", shotCaption="";

void QueueShot(string symbol,ulong id,ulong order,ulong deal)
{
   int n=ArraySize(jobs);
   if(n>62 || ArrayResize(jobs,n+2)<0) { Print("SHOT queue full"); return; }
   for(int k=n;k<n+2;k++) {
      jobs[k].symbol=symbol; jobs[k].id=id; jobs[k].order=order; jobs[k].deal=deal;
      jobs[k].tf=(k==n ? PERIOD_M15 : PERIOD_M1);
      jobs[k].caption="";
   }
}

void CleanupShot()
{
   if(shotChart>0) ChartClose(shotChart);
   if(shotFile!="" && FileIsExist(shotFile)) FileDelete(shotFile);
   shotChart=0; shotFile=""; shotAge=0; shotStage=0;
}

void FinishShot(string status)
{
   Print("SHOT #",jobs[0].id," ",EnumToString(jobs[0].tf)," ",status);
   CleanupShot();
   ArrayRemove(jobs,0,1);
}

bool ShotLine(string name,double price,color col,int digits,int row)
{
   if(price<=0) return true;
   string key="bridge_"+name, label=key+"_label";
   return ObjectCreate(shotChart,key,OBJ_HLINE,0,0,price)
       && ObjectSetInteger(shotChart,key,OBJPROP_COLOR,col)
       && ObjectSetInteger(shotChart,key,OBJPROP_WIDTH,2)
       && ObjectCreate(shotChart,label,OBJ_LABEL,0,0,0)
       && ObjectSetInteger(shotChart,label,OBJPROP_XDISTANCE,18)
       && ObjectSetInteger(shotChart,label,OBJPROP_YDISTANCE,32+row*24)
       && ObjectSetInteger(shotChart,label,OBJPROP_FONTSIZE,13)
       && ObjectSetInteger(shotChart,label,OBJPROP_COLOR,col)
       && ObjectSetString(shotChart,label,OBJPROP_TEXT,name+"  "+DoubleToString(price,digits));
}

bool StreamShot(uchar &png[])
{
   uchar key[], encoded[];
   if(CryptEncode(CRYPT_BASE64,png,key,encoded)<=0) return false;
   int size=ArraySize(encoded);
   for(int i=0;i<size;i+=3000)
   {
      int count=(int)MathMin(3000,size-i);
      string msg=StringFormat("{\"type\":\"SHOT\",\"offset\":%d,\"size\":%d,\"caption\":\"%s\",\"chunk\":\"%s\"}\n",
         i,size,CleanJsonString(shotCaption),CharArrayToString(encoded,i,count,CP_UTF8));
      if(!SendLargeString(msg)) { Reconnect(); return false; }
   }
   return true;
}

void ProcessShot()
{
   if(ArraySize(jobs)==0) return;
   if(++shotAge>25) { FinishShot("timeout stage="+IntegerToString(shotStage)+" err="+IntegerToString(GetLastError())); return; }
   string sym=jobs[0].symbol;
   ENUM_TIMEFRAMES tf=jobs[0].tf;
   if(shotStage==0)
   {
      int d=(int)SymbolInfoInteger(sym,SYMBOL_DIGITS);
      if(jobs[0].caption=="")
      {
      if(jobs[0].deal>0 && HistoryDealSelect(jobs[0].deal))
         jobs[0].id=(ulong)HistoryDealGetInteger(jobs[0].deal,DEAL_POSITION_ID);
      else if(jobs[0].order>0 && HistoryOrderSelect(jobs[0].order))
         jobs[0].id=(ulong)HistoryOrderGetInteger(jobs[0].order,ORDER_POSITION_ID);
      if(jobs[0].id==0) return;
      for(int i=PositionsTotal()-1;i>=0;i--)
      {
         if(PositionGetTicket(i)==0 || PositionGetString(POSITION_SYMBOL)!=sym ||
            (ulong)PositionGetInteger(POSITION_IDENTIFIER)!=jobs[0].id) continue;
         double entry=PositionGetDouble(POSITION_PRICE_OPEN), tp=PositionGetDouble(POSITION_TP), sl=PositionGetDouble(POSITION_SL);
         int count=(tf==PERIOD_M15 && ArraySize(jobs)>1 ? 2 : 1);
         string side=PositionGetInteger(POSITION_TYPE)==POSITION_TYPE_BUY ? "BUY" : "SELL";
         shotCaption=StringFormat("%s \n%s \n#%I64u \nEntry %s \nTP %s \nSL %s",sym,side,jobs[0].id,DoubleToString(entry,d),tp>0?DoubleToString(tp,d):"-",sl>0?DoubleToString(sl,d):"-");
         if(tp<=0 || sl<=0) Print("SHOT missing broker level: ",shotCaption);
         for(int j=0;j<count;j++) {
            jobs[j].id=jobs[0].id; jobs[j].caption=shotCaption;
            jobs[j].entry=entry; jobs[j].tp=tp; jobs[j].sl=sl;
         }
         break;
      }
      }
      if(jobs[0].caption=="") return;
      {
         double entry=jobs[0].entry, tp=jobs[0].tp, sl=jobs[0].sl;
         shotCaption=(tf==PERIOD_M15 ? "M15 | " : "M1 | ")+jobs[0].caption;
         shotChart=ChartOpen(sym,tf);
         if(shotChart<=0) { FinishShot("ChartOpen failed"); return; }
         shotFile=StringFormat("shot_%I64d_%I64u.png",shotChart,GetTickCount64());
         ChartSetInteger(shotChart,CHART_AUTOSCROLL,true);
         ChartSetInteger(shotChart,CHART_SHOW_TRADE_LEVELS,false);
         ChartSetInteger(shotChart,CHART_SHOW_GRID,false);

         // Background & Text
         ChartSetInteger(shotChart, CHART_COLOR_BACKGROUND, clrWhite);
         ChartSetInteger(shotChart, CHART_COLOR_FOREGROUND, clrBlack);

         // Bullish Candles (صعودی)
         ChartSetInteger(shotChart, CHART_COLOR_CANDLE_BULL, clrGreen);
         ChartSetInteger(shotChart, CHART_COLOR_CHART_UP, clrGreen);

         // Bearish Candles (نزولی)
         ChartSetInteger(shotChart, CHART_COLOR_CANDLE_BEAR, clrRed);
         ChartSetInteger(shotChart, CHART_COLOR_CHART_DOWN, clrRed);

         ChartSetInteger(shotChart,CHART_SHOW_OHLC,true);

         ChartSetInteger(shotChart,CHART_MODE,CHART_CANDLES);
         ChartSetInteger(shotChart,CHART_SCALE,3);
         ChartNavigate(shotChart,CHART_END,0);
         if(!ShotLine("Entry",entry,clrGold,d,0) || !ShotLine("TP",tp,clrLime,d,1) || !ShotLine("SL",sl,clrTomato,d,2))
         { FinishShot("drawing failed"); return; }
         ChartRedraw(shotChart); shotStage=1; return;
      }
      return;
   }
   if(shotStage==1)
   {
      MqlRates bars[];
      int n=CopyRates(sym,tf,0,100,bars);
      if(n<1 || ChartGetInteger(shotChart,CHART_VISIBLE_BARS)<1) return;
      double lo=bars[0].low, hi=bars[0].high;
      for(int k=0;k<n;k++) { lo=MathMin(lo,bars[k].low); hi=MathMax(hi,bars[k].high); }
      string names[]={"bridge_Entry","bridge_TP","bridge_SL"};
      for(int k=0;k<3;k++)
      {
         double p=ObjectGetDouble(shotChart,names[k],OBJPROP_PRICE);
         if(p>0) { lo=MathMin(lo,p); hi=MathMax(hi,p); }
      }
      double pad=MathMax((hi-lo)*0.15,10*SymbolInfoDouble(sym,SYMBOL_POINT));
      ChartSetInteger(shotChart,CHART_SCALEFIX,true);
      ChartSetDouble(shotChart,CHART_FIXED_MAX,hi+pad);
      ChartSetDouble(shotChart,CHART_FIXED_MIN,lo-pad);
      ChartRedraw(shotChart); shotStage=2; return;
   }
   if(shotStage==2)
   {
      ResetLastError();
      if(!ChartScreenShot(shotChart,shotFile,1280,720,ALIGN_RIGHT))
      { FinishShot("ChartScreenShot failed: "+IntegerToString(GetLastError())); return; }
      shotStage=3; return;
   }
   int f=FileOpen(shotFile,FILE_READ|FILE_BIN);
   if(f==INVALID_HANDLE) return;
   ulong size=FileSize(f);
   if(size>6000000) { FileClose(f); FinishShot("image too large"); return; }
   uchar png[];
   uint got=FileReadArray(f,png,0,(int)size);
   FileClose(f);
   if(got!=size || got<12 || png[got-8]!=73 || png[got-7]!=69 || png[got-6]!=78 || png[got-5]!=68) return;
   FinishShot(StreamShot(png)?"sent to Go":"transfer failed");
}
