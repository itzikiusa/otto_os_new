SELECT g, {b_utc} AS t, sum(v) AS v FROM (
               SELECT g, b, pod, argMin(v, rank) AS v FROM (
                 SELECT {g} AS g, {b} AS b, pod, metric, {rank} AS rank, {MEAN_V} AS v
                 FROM ({src})
                 GROUP BY g, b, pod, metric, rank
               ) GROUP BY g, b, pod
             ) GROUP BY g, b ORDER BY g, b