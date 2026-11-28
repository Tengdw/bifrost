import { useEffect, useId, useRef, useState } from "react";
import type { KeyboardEvent } from "react";
import { init, use } from "echarts/core";
import type { ComposeOption, EChartsType } from "echarts/core";
import { LineChart, PieChart } from "echarts/charts";
import type { LineSeriesOption, PieSeriesOption } from "echarts/charts";
import { GridComponent, TooltipComponent } from "echarts/components";
import type {
  GridComponentOption,
  TooltipComponentOption,
} from "echarts/components";
import { SVGRenderer } from "echarts/renderers";

use([LineChart, PieChart, GridComponent, TooltipComponent, SVGRenderer]);

export type ChartOption = ComposeOption<
  | LineSeriesOption
  | PieSeriesOption
  | GridComponentOption
  | TooltipComponentOption
>;

export function Chart({
  option,
  label,
  pointLabels,
}: {
  option: ChartOption;
  label: string;
  pointLabels?: string[];
}) {
  const element = useRef<HTMLDivElement>(null);
  const chart = useRef<EChartsType>(null);
  const instructionsId = useId();
  const [pointIndex, setPointIndex] = useState<number | null>(null);
  const lastPoint = (pointLabels?.length ?? 0) - 1;
  const activePoint =
    pointIndex === null ? null : Math.min(pointIndex, lastPoint);

  useEffect(() => {
    const target = element.current;
    if (!target) return;
    const instance = init(target, undefined, { renderer: "svg" });
    chart.current = instance;
    const observer = new ResizeObserver(() => instance.resize());
    observer.observe(target);
    return () => {
      observer.disconnect();
      instance.dispose();
      chart.current = null;
    };
  }, []);

  useEffect(() => {
    chart.current?.setOption({ animation: false, ...option }, true);
  }, [option]);

  useEffect(() => {
    if (activePoint === null || activePoint < 0) return;
    const instance = chart.current;
    instance?.dispatchAction({
      type: "showTip",
      seriesIndex: 0,
      dataIndex: activePoint,
    });
    return () => {
      instance?.dispatchAction({ type: "hideTip" });
      instance?.dispatchAction({
        type: "updateAxisPointer",
        currTrigger: "leave",
      });
    };
  }, [activePoint, option]);

  function movePoint(event: KeyboardEvent<HTMLDivElement>) {
    if (event.altKey || event.ctrlKey || event.metaKey) return;
    const current = activePoint ?? lastPoint;
    let next: number;
    switch (event.key) {
      case "ArrowLeft":
        next = Math.max(0, current - 1);
        break;
      case "ArrowRight":
        next = Math.min(lastPoint, current + 1);
        break;
      case "Home":
        next = 0;
        break;
      case "End":
        next = lastPoint;
        break;
      default:
        return;
    }
    event.preventDefault();
    setPointIndex(next);
  }

  if (lastPoint < 0) {
    return (
      <div ref={element} className="chart" role="img" aria-label={label} />
    );
  }

  return (
    <div
      className="chart-interaction"
      role="group"
      tabIndex={0}
      aria-label={label}
      aria-describedby={instructionsId}
      onFocus={() => setPointIndex(lastPoint)}
      onBlur={() => setPointIndex(null)}
      onKeyDown={movePoint}
    >
      <span className="dashboard-visually-hidden" id={instructionsId}>
        使用左右方向键查看日期，Home 和 End 跳到首日和末日。
      </span>
      <div ref={element} className="chart" aria-hidden="true" />
      <span className="dashboard-visually-hidden" role="status">
        {activePoint === null ? "" : pointLabels?.[activePoint]}
      </span>
    </div>
  );
}
