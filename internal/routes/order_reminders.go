package routes

import (
 "net/http"
 "time"
 "github.com/gin-gonic/gin"
 "gorm.io/gorm"
)

type orderReminder struct {
 ID int64 `json:"id"`
 Name string `json:"name"`
 Weekday int `json:"weekday"`
 Hour int `json:"hour"`
 Minute int `json:"minute"`
 RepeatMinutes int `json:"repeat_minutes"`
 ScheduledAt time.Time `json:"scheduled_at"`
 NextAt time.Time `json:"next_at"`
 Enabled bool `json:"enabled"`
}

func RegisterOrderReminderRoutes(api *gin.RouterGroup, db *gorm.DB) {
 api.GET("/order-reminders", func(c *gin.Context) {
  rows := []orderReminder{}
  if err := db.WithContext(c.Request.Context()).Table("order_reminders").Order("next_at, id").Find(&rows).Error; err != nil {
   c.JSON(500, gin.H{"error":"Hatırlatmalar alınamadı"}); return
  }
  c.JSON(200, gin.H{"items":rows, "now":time.Now()})
 })
 api.POST("/order-reminders", func(c *gin.Context) {
  var row orderReminder
  if c.ShouldBindJSON(&row)!=nil || len(row.Name)==0 || len([]rune(row.Name))>200 || row.Weekday<0 || row.Weekday>6 || row.Hour<0 || row.Hour>23 || row.Minute<0 || row.Minute>59 || row.RepeatMinutes<1 || row.RepeatMinutes>1440 {
   c.JSON(400,gin.H{"error":"Geçersiz hatırlatma ayarları"});return
  }
  loc:=time.FixedZone("TRT",3*3600)
  now:=time.Now().In(loc)
  due:=time.Date(now.Year(),now.Month(),now.Day(),row.Hour,row.Minute,0,0,loc).AddDate(0,0,(row.Weekday-int(now.Weekday())+7)%7)
  if due.Before(now) { due=due.AddDate(0,0,7) }
  if err:=db.WithContext(c.Request.Context()).Exec("INSERT INTO order_reminders (name,weekday,hour,minute,repeat_minutes,scheduled_at,next_at) VALUES (?,?,?,?,?,?,?)",row.Name,row.Weekday,row.Hour,row.Minute,row.RepeatMinutes,due,due).Error;err!=nil {c.JSON(500,gin.H{"error":"Kayıt oluşturulamadı"});return}
  c.Status(201)
 })
 api.POST("/order-reminders/:id/action",func(c *gin.Context){
  var input struct { Action string `json:"action"`; ScheduledAt time.Time `json:"scheduled_at"`; NextAt time.Time `json:"next_at"` }
  if c.ShouldBindJSON(&input)!=nil || (input.Action!="approve" && input.Action!="reject" && input.Action!="snooze") || input.ScheduledAt.IsZero() || input.NextAt.IsZero() {c.JSON(400,gin.H{"error":"Geçersiz işlem"});return}
  conflict:=false
  err:=db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
   var row orderReminder
   result:=tx.Raw("SELECT * FROM order_reminders WHERE id = ? FOR UPDATE",c.Param("id")).Scan(&row)
   if result.Error!=nil{return result.Error}
   now:=time.Now()
   if row.ID==0 || !row.Enabled || !row.ScheduledAt.Equal(input.ScheduledAt) || !row.NextAt.Equal(input.NextAt) || row.NextAt.After(now) {conflict=true;return nil}
   scheduled:=row.ScheduledAt
   next:=now.Add(time.Duration(row.RepeatMinutes)*time.Minute)
   if input.Action=="approve" {
    for !scheduled.After(now) { scheduled=scheduled.AddDate(0,0,7) }
    next=scheduled
   }
   if err:=tx.Exec("UPDATE order_reminders SET scheduled_at=?, next_at=? WHERE id=?",scheduled,next,row.ID).Error;err!=nil{return err}
   return tx.Exec("INSERT INTO order_reminder_events (reminder_id,action) VALUES (?,?)",row.ID,input.Action).Error
  })
  if err!=nil {c.JSON(500,gin.H{"error":"İşlem kaydedilemedi"});return}
  if conflict {c.JSON(http.StatusConflict,gin.H{"error":"Hatırlatma başka bir cihazda güncellendi veya henüz zamanı gelmedi"});return}
  c.Status(204)
 })
}
