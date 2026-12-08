SELECT g, {b_utc} AS t, sum(v) AS v FROM (
               SELECT {g} AS g, {b} AS b, pod, series, {DELTA_V} / {step} AS v
               FROM ({src})
               GROUP BY g, b, pod, series
             ) GROUP BY g, b ORDER BY g, b