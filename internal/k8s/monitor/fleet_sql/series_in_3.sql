SELECT g, {b_utc} AS t, if(sum(d) > 0, 100 * sumIf(d, startsWith({code}, '5')) / sum(d), 0) AS v FROM (
               SELECT {g} AS g, {b} AS b, pod, series, any(labels) AS lb, {DELTA_V} AS d
               FROM ({src})
               GROUP BY g, b, pod, series
             ) GROUP BY g, b ORDER BY g, b