SELECT class AS g, {b_utc} AS t, count() AS v FROM (
               SELECT class, {eb} AS b FROM k8s_events
               WHERE kind = 'restart' AND {r}{fs}
             ) GROUP BY g, b ORDER BY g, b