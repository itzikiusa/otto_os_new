SELECT {cols}, pod, metric, {rank} AS rank, tupleElement(max(v_last), 2) AS mem_last, sum(v_sum) / sum(n) AS mem_avg, max(v_max) AS mem_max
         FROM ({src})
         GROUP BY {cols}, pod, metric