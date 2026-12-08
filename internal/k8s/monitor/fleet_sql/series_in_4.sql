SELECT g, {b_utc} AS t, if(sumIf(d, is_count) > 0, 1000 * sumIf(d, NOT is_count) / sumIf(d, is_count), 0) AS v FROM (
               SELECT {g} AS g, {b} AS b, pod, series, metric, metric IN ({counts}) AS is_count, {DELTA_V} AS d
               FROM ({src})
               GROUP BY g, b, pod, series, metric
             ) GROUP BY g, b ORDER BY g, b