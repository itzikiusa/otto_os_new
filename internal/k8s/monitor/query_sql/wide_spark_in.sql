SELECT namespace, workload, {b_utc} AS t, if(sum(n) > 0, sum(mem_sum) / sum(n), 0) AS mem, sum(req) / {step} AS rps
         FROM (
           SELECT {b} AS b, namespace, workload, n, mem_sum, req
           FROM {table} WHERE {time} AND cluster_id = {cid}{ns}
         ) GROUP BY namespace, workload, b ORDER BY namespace, workload, b