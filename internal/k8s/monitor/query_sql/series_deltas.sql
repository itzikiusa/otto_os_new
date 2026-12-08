SELECT {cols}, pod, series{m}, any(labels) AS lb, {DELTA} AS delta
           FROM ({src})
           GROUP BY {cols}, pod, series{m}